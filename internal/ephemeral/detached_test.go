package ephemeral

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// The test binary is its own supervisor, as the agent binary is.
func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "exec" && os.Args[2] == "--supervise" {
		os.Exit(Supervise(os.Args[3]))
	}
	os.Exit(m.Run())
}

func detached(argv ...string) *agentv1.ExecRequest {
	request := execRequest(argv...)
	request.Launch.Detach = true
	return request
}

func targetPath(home string) string {
	return filepath.Join(home, ".local", "state", "machinarchy", "exec", "ops", "op-1", "target-1")
}

func status(t *testing.T, query ...int64) agentv1.ExecReply {
	t.Helper()
	request := newRequest(agentv1.ExecActionStatus)
	if len(query) == 2 {
		request.Status = &agentv1.ExecStatusQuery{StdoutFrom: query[0], StderrFrom: query[1]}
	}
	return send(t, seal(t, request))
}

func act(t *testing.T, action agentv1.ExecAction) string {
	t.Helper()
	reply := send(t, seal(t, newRequest(action)))
	if reply.Refusal != nil {
		t.Fatalf("%s refused: %+v", action, reply.Refusal)
	}
	return reply.Ack
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !check(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func waitState(t *testing.T, want agentv1.ExecState) agentv1.ExecReply {
	t.Helper()
	var reply agentv1.ExecReply
	eventually(t, string(want), func() bool { reply = status(t); return reply.State == want })
	return reply
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

func waitFile(t *testing.T, path string) string {
	t.Helper()
	var content string
	eventually(t, path, func() bool { content = readFile(t, path); return strings.HasSuffix(content, "\n") })
	return content
}

func TestDetachedRunLifecycle(t *testing.T) {
	home := setHome(t)
	t.Setenv("MARKER", "inherited")
	launched := send(t, seal(t, detached("sh", "-c", `pwd; echo "$MARKER"; umask; cat; echo oops >&2; while [ ! -f go ]; do sleep 0.1; done; exit 5`)))
	if launched.Refusal != nil || launched.State != agentv1.ExecStateRunning || launched.Existing || launched.Supervisor != agentv1.ExecSupervisorSetsid {
		t.Fatalf("launch = %+v (%+v)", launched, launched.Refusal)
	}
	target := targetPath(home)
	if act(t, agentv1.ExecActionCleanup) != agentv1.ExecAckBusy {
		t.Fatal("cleanup removed a running target")
	}
	for _, name := range []string{fileSpec, fileClaimed} {
		if exists(filepath.Join(target, name)) {
			t.Errorf("%s with argv and environment was kept", name)
		}
	}
	err := filepath.Walk(target, func(path string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s has mode %v", path, info.Mode())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	reply := waitState(t, agentv1.ExecStateExited)
	wantExit(t, reply, 5)
	if got := streamText(reply.Stdout); got != home+"\ninherited\n0077\n" || streamText(reply.Stderr) != "oops\n" || reply.TimedOut || reply.Cancelled {
		t.Fatalf("reply = %+v, stdout %q", reply, got)
	}
	next := status(t, reply.Stdout.Size, 2)
	if len(next.Stdout.Data) != 0 || next.Stdout.From != reply.Stdout.Size || string(next.Stderr.Data) != "ps\n" || next.Stderr.From != 2 {
		t.Fatalf("offsets: %+v %+v", next.Stdout, next.Stderr)
	}
	log := readFile(t, filepath.Join(target, "..", "..", "..", "tasks.log"))
	if !strings.Contains(log, "task=exec.run operation=op-1 outcome=failed\n") || strings.Contains(log, "oops") {
		t.Fatalf("task log = %q", log)
	}
	if act(t, agentv1.ExecActionCancel) != agentv1.ExecAckDone {
		t.Fatal("cancel after the exit was not done")
	}
	if act(t, agentv1.ExecActionCleanup) != agentv1.ExecAckDone || status(t).State != agentv1.ExecStateMissing || exists(filepath.Dir(target)) {
		t.Fatal("cleanup left the target behind")
	}
	if act(t, agentv1.ExecActionCleanup) != agentv1.ExecAckDone || act(t, agentv1.ExecActionCancel) != agentv1.ExecAckDone {
		t.Fatal("a missing target is not done")
	}
}

func TestRelaunchAdoptsAndNeverStartsTwice(t *testing.T) {
	home := setHome(t)
	first := detached("sh", "-c", "echo x >>count; exit 7")
	send(t, seal(t, first))
	waitState(t, agentv1.ExecStateExited)
	again := send(t, seal(t, detached("sh", "-c", "echo x >>count")))
	if !again.Existing || again.State != agentv1.ExecStateExited || *again.ExitCode != 7 {
		t.Fatalf("relaunch = %+v", again)
	}
	wantRefusal(t, "same command ID", send(t, seal(t, first)), agentv1.RefusalReplayed)
	if got := readFile(t, filepath.Join(home, "count")); got != "x\n" {
		t.Fatalf("count = %q", got)
	}
}

func TestConcurrentLaunchRunsOnce(t *testing.T) {
	home := setHome(t)
	inputs := make([][]byte, 8)
	for i := range inputs {
		inputs[i] = seal(t, detached("sh", "-c", "echo x >>count"))
	}
	replies := make([]agentv1.ExecReply, len(inputs))
	var wait sync.WaitGroup
	for i := range inputs {
		wait.Go(func() { replies[i] = send(t, inputs[i]) })
	}
	wait.Wait()
	started := 0
	for _, reply := range replies {
		switch {
		case reply.Refusal != nil:
			wantRefusal(t, "concurrent launch", reply, agentv1.RefusalBusy)
		case !reply.Existing:
			started++
		}
	}
	waitState(t, agentv1.ExecStateExited)
	if got := readFile(t, filepath.Join(home, "count")); started != 1 || got != "x\n" {
		t.Fatalf("%d launches started, count = %q", started, got)
	}
}

func TestKilledSupervisorIsLostAndNeverRerun(t *testing.T) {
	home := setHome(t)
	send(t, seal(t, detached("sh", "-c", "echo x >>count; exec sleep 30")))
	target := targetPath(home)
	pid, err := strconv.Atoi(strings.TrimSpace(waitFile(t, filepath.Join(target, fileStarted))))
	if err != nil {
		t.Fatal(err)
	}
	waitFile(t, filepath.Join(home, "count"))
	var child childRecord
	eventually(t, "child record", func() bool { return readJSON(filepath.Join(target, fileChild), &child) == nil })
	t.Cleanup(func() { _ = syscall.Kill(-child.PID, syscall.SIGKILL) })
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	reply := waitState(t, agentv1.ExecStateLost)
	if reply.ExitCode != nil {
		t.Fatalf("lost run has an exit code: %+v", reply)
	}
	again := send(t, seal(t, detached("sh", "-c", "echo x >>count")))
	if !again.Existing || again.State != agentv1.ExecStateLost {
		t.Fatalf("relaunch of a lost target = %+v", again)
	}
	// On Linux the surviving program can be identified, and so stopped.
	want := agentv1.ExecAckDone
	if runtime.GOOS == "linux" {
		want = agentv1.ExecAckSent
	}
	if got := act(t, agentv1.ExecActionCancel); got != want {
		t.Fatalf("cancel of a lost run = %q, want %q", got, want)
	}
	if runtime.GOOS == "linux" {
		eventually(t, "the orphan to stop", func() bool { return processStart(child.PID) == "" })
	}
	if act(t, agentv1.ExecActionCleanup) != agentv1.ExecAckDone {
		t.Fatal("cleanup of a lost target")
	}
	if got := readFile(t, filepath.Join(home, "count")); got != "x\n" {
		t.Fatalf("count = %q", got)
	}
	log := readFile(t, filepath.Join(home, ".local", "state", "machinarchy", "exec", "tasks.log"))
	if !strings.Contains(log, "outcome=lost") {
		t.Fatalf("task log = %q", log)
	}
}

// A recorded process ID that now belongs to something else is left alone.
func TestCancelDoesNotSignalAReusedProcessID(t *testing.T) {
	home := setHome(t)
	target := makeTarget(t, home, "target-1", time.Now().Add(-time.Hour))
	if err := writeJSON(filepath.Join(target, fileChild), childRecord{PID: os.Getpid(), Start: "1", Boot: bootID()}); err != nil {
		t.Fatal(err)
	}
	if got := act(t, agentv1.ExecActionCancel); got != agentv1.ExecAckDone {
		t.Fatalf("cancel = %q", got)
	}
}

func TestDetachedTimeoutAndCancel(t *testing.T) {
	for name, tc := range map[string]struct {
		script   string
		cancel   bool
		exitCode int
	}{
		"timeout":               {"sleep 30", false, 143},
		"timeout, TERM ignored": {"trap '' TERM; sleep 30", false, 137},
		"cancel":                {"sleep 30", true, 143},
		"cancel, TERM ignored":  {"trap '' TERM; echo ready; sleep 30", true, 137},
	} {
		t.Run(name, func(t *testing.T) {
			home := setHome(t)
			request := detached("sh", "-c", tc.script)
			if !tc.cancel {
				request.Launch.TimeoutSeconds = 1
			}
			send(t, seal(t, request))
			if tc.cancel {
				if tc.exitCode == 137 {
					waitFile(t, filepath.Join(targetPath(home), fileStdout))
				}
				if got := act(t, agentv1.ExecActionCancel); got != agentv1.ExecAckSent {
					t.Fatalf("cancel = %q", got)
				}
			}
			reply := waitState(t, agentv1.ExecStateExited)
			wantExit(t, reply, tc.exitCode)
			if reply.TimedOut == tc.cancel || reply.Cancelled != tc.cancel {
				t.Fatalf("timed out %v, cancelled %v", reply.TimedOut, reply.Cancelled)
			}
		})
	}
}

// makeTarget writes a target as a launch leaves it before the supervisor
// starts.
func makeTarget(t *testing.T, home, name string, started time.Time) string {
	t.Helper()
	dir, err := openStateDir("")
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir.opsDir(), "op-1", name)
	if !strings.HasPrefix(target, home) {
		t.Fatalf("target %s outside %s", target, home)
	}
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	meta := targetMeta{Version: targetVersion, Supervisor: agentv1.ExecSupervisorSetsid, Task: agentv1.TaskExecRun,
		OperationID: "op-1", Started: started, RetentionDays: agentv1.DefaultExecRetentionDays}
	if err := writeJSON(filepath.Join(target, fileMeta), meta); err != nil {
		t.Fatal(err)
	}
	return target
}

func TestTargetStatesBeforeTheStart(t *testing.T) {
	home := setHome(t)
	if status(t).State != agentv1.ExecStateMissing {
		t.Fatal("never launched is not missing")
	}
	target := makeTarget(t, home, "target-1", time.Now())
	if got := status(t).State; got != agentv1.ExecStateRunning {
		t.Fatalf("supervisor still starting = %s", got)
	}
	makeTarget(t, home, "target-1", time.Now().Add(-2*startingGrace))
	if got := status(t).State; got != agentv1.ExecStateLost {
		t.Fatalf("supervisor that never came = %s", got)
	}
	lock, err := lockFile(filepath.Join(target, fileLaunchLock), true)
	if err != nil {
		t.Fatal(err)
	}
	if got := status(t).State; got != agentv1.ExecStateRunning {
		t.Fatalf("launch in progress = %s", got)
	}
	wantRefusal(t, "launch in progress", send(t, seal(t, detached("true"))), agentv1.RefusalBusy)
	if act(t, agentv1.ExecActionCleanup) != agentv1.ExecAckBusy {
		t.Fatal("cleanup removed a launch in progress")
	}
	_ = lock.Close()

	// A newer format is reported and not adopted as anything else.
	if err := os.WriteFile(filepath.Join(target, fileMeta), []byte(`{"version":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := status(t); got.State != agentv1.ExecStateUnsupported || got.Stdout != nil {
		t.Fatalf("newer format = %+v", got)
	}
	if got := send(t, seal(t, detached("true"))); !got.Existing || got.State != agentv1.ExecStateUnsupported {
		t.Fatalf("launch over a newer format = %+v", got)
	}

	// A launch that died before meta never started anything, so it may run.
	if err := os.Remove(filepath.Join(target, fileMeta)); err != nil {
		t.Fatal(err)
	}
	if got := status(t).State; got != agentv1.ExecStateMissing {
		t.Fatalf("dead launch = %s", got)
	}
	if got := send(t, seal(t, detached("true"))); got.Existing || got.Refusal != nil {
		t.Fatalf("launch after a dead one = %+v", got)
	}
	wantExit(t, waitState(t, agentv1.ExecStateExited), 0)
}

// specTarget is a target whose supervisor has not taken the spec yet.
func specTarget(t *testing.T, home, name string, started time.Time) string {
	t.Helper()
	target := makeTarget(t, home, name, started)
	for _, file := range []string{fileStdout, fileStderr} {
		if err := os.WriteFile(filepath.Join(target, file), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	spec := targetSpec{Argv: toBytes([]string{"sh", "-c", "echo x >>count"}), Dir: []byte(home), TimeoutSeconds: 30,
		MaxFileBytes: agentv1.DefaultExecOutputFileBytes, KillGraceMillis: 100}
	if err := writeJSON(filepath.Join(target, fileSpec), spec); err != nil {
		t.Fatal(err)
	}
	return target
}

// supervise runs the supervisor in its own process: it changes its own limits.
func supervise(t *testing.T, target string) int {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	process, err := os.StartProcess(self, []string{self, "exec", "--supervise", target}, &os.ProcAttr{Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	state, err := process.Wait()
	if err != nil {
		t.Fatal(err)
	}
	return state.ExitCode()
}

func TestSpecIsTakenOnceAndEarlyCancelRunsNothing(t *testing.T) {
	home := setHome(t)
	prepare := func(name string) string { return specTarget(t, home, name, time.Now()) }
	target := prepare("target-1")
	if first, second := supervise(t, target), supervise(t, target); first != ExitReplied || second != ExitNoReply {
		t.Fatalf("supervisors = %d, %d", first, second)
	}
	if got := readFile(t, filepath.Join(home, "count")); got != "x\n" {
		t.Fatalf("count = %q", got)
	}
	cancelled := prepare("target-2")
	if err := os.WriteFile(filepath.Join(cancelled, fileCancelled), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	supervise(t, cancelled)
	if got := readFile(t, filepath.Join(cancelled, fileExit)); got != "130\n" || readFile(t, filepath.Join(home, "count")) != "x\n" {
		t.Fatalf("exit = %q", got)
	}
	for _, bad := range []string{"", "relative/exec/ops/a/b", home, target + "/../target-1", filepath.Join(home, "ops", "a", "b")} {
		if Supervise(bad) != ExitUsage {
			t.Errorf("Supervise(%q) accepted", bad)
		}
	}
}

func TestOutputFileCap(t *testing.T) {
	home := setHome(t)
	request := detached("head", "-c", "3000000", "/dev/zero")
	request.Launch.MaxOutputFileBytes = agentv1.MinExecOutputFileBytes
	send(t, seal(t, request))
	reply := waitState(t, agentv1.ExecStateExited)
	if *reply.ExitCode == 0 || reply.Stdout.Size != agentv1.MinExecOutputFileBytes {
		t.Fatalf("exit %d, %d bytes", *reply.ExitCode, reply.Stdout.Size)
	}
	if exists(filepath.Join(targetPath(home), fileSpec)) {
		t.Fatal("spec kept")
	}
}

func TestDefaultsReachTheTarget(t *testing.T) {
	home := setHome(t)
	var spec targetSpec
	target := filepath.Join(home, "t")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	e := testExecutor(nil, &syncBuffer{})
	request := detached("true")
	if err := e.prepare(target, request, []string{"true"}, targetMeta{}); err != nil {
		t.Fatal(err)
	}
	if err := readJSON(filepath.Join(target, fileSpec), &spec); err != nil || spec.MaxFileBytes != 100<<20 {
		t.Fatalf("spec = %+v, %v", spec, err)
	}
	send(t, seal(t, detached("true")))
	var meta targetMeta
	if err := readJSON(filepath.Join(targetPath(home), fileMeta), &meta); err != nil || meta.RetentionDays != 7 {
		t.Fatalf("meta = %+v, %v", meta, err)
	}
	waitState(t, agentv1.ExecStateExited)
}

func TestChunkOffsets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stdout")
	content := make([]byte, 100<<10)
	for i := range content {
		content[i] = byte(i % 251)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	size := int64(len(content))
	for name, tc := range map[string]struct{ from, wantFrom, length int64 }{
		"start":                    {0, 0, 32 << 10},
		"inside the head":          {15<<10 - 1, 15<<10 - 1, 32 << 10},
		"behind, past the head":    {15 << 10, size - 32<<10, 32 << 10},
		"close to the end":         {size - 10, size - 10, 10},
		"at the end":               {size, size, 0},
		"beyond the end":           {size + 100, size, 0},
		"exactly one chunk behind": {size - 32<<10, size - 32<<10, 32 << 10},
	} {
		got := chunk(path, tc.from)
		if got.Size != size || got.From != tc.wantFrom || int64(len(got.Data)) != tc.length ||
			!bytes.Equal(got.Data, content[got.From:got.From+tc.length]) {
			t.Errorf("%s: from %d, %d bytes, size %d", name, got.From, len(got.Data), got.Size)
		}
	}
}

func TestSweep(t *testing.T) {
	home := setHome(t)
	old := time.Now().Add(-8 * 24 * time.Hour)
	age := func(target string) {
		for _, name := range []string{fileMeta, fileStdout, fileStderr, fileExit, ""} {
			if path := filepath.Join(target, name); exists(path) {
				if err := os.Chtimes(path, old, old); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	finished := func(name string, retention int) string {
		target := makeTarget(t, home, name, old)
		if err := writeJSON(filepath.Join(target, fileMeta), targetMeta{Version: targetVersion, Started: old, RetentionDays: retention}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, fileExit), []byte("0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		age(target)
		return target
	}
	expired := finished("expired", 7)
	kept := finished("long-retention", 30)
	recent := makeTarget(t, home, "recent", time.Now())
	lost := makeTarget(t, home, "lost", old)
	age(lost)
	running := makeTarget(t, home, "running", old)
	alive, err := lockFile(filepath.Join(running, fileAliveLock), true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = alive.Close() }()
	age(running)
	newer := makeTarget(t, home, "newer", old)
	if err := os.WriteFile(filepath.Join(newer, fileMeta), []byte(`{"version":9}`), 0o600); err != nil {
		t.Fatal(err)
	}
	age(newer)
	// The old shell runner's directories are never touched.
	runner := filepath.Join(home, ".local", "state", "machinarchy", "ops", "op", "t")
	if err := os.MkdirAll(runner, 0o700); err != nil {
		t.Fatal(err)
	}
	age(runner)

	send(t, seal(t, detached("true"))) // a launch sweeps
	for path, want := range map[string]bool{expired: false, lost: false, kept: true, recent: true, running: true, newer: true, runner: true} {
		if exists(path) != want {
			t.Errorf("%s exists = %v, want %v", filepath.Base(path), !want, want)
		}
	}
	waitState(t, agentv1.ExecStateExited)
}

// fakeTools puts stand-ins for the systemd tools first on PATH.
func fakeTools(t *testing.T, scripts map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, script := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return dir
}

func TestSelectSupervisor(t *testing.T) {
	root := os.Geteuid() == 0
	pick := func(root, other string) string {
		if os.Geteuid() == 0 {
			return root
		}
		return other
	}
	for name, tc := range map[string]struct {
		loginctl, systemctl, want string
	}{
		"manager and lingering": {"echo Linger=yes", `[ "$1" = --user ] || echo degraded`, pick("systemd", "systemd-user")},
		"no lingering":          {"echo Linger=no", `echo running`, pick("systemd", "setsid")},
		"no manager":            {"echo Linger=yes", "echo offline; exit 1", "setsid"},
	} {
		t.Run(name, func(t *testing.T) {
			fakeTools(t, map[string]string{"systemd-run": "exit 0", "loginctl": tc.loginctl, "systemctl": tc.systemctl})
			if got := selectSupervisor(); got != tc.want {
				t.Fatalf("selectSupervisor() = %q, want %q (root %v)", got, tc.want, root)
			}
		})
	}
}

func TestSystemdRunAndItsFallback(t *testing.T) {
	for name, tc := range map[string]struct {
		script, want string
	}{
		// Stands in for systemd: record the options, then run the command.
		"started":   {`echo "$@" >"$HOME/options"; while [ "$1" != -- ]; do shift; done; shift; "$@" </dev/null >/dev/null 2>&1 &`, agentv1.ExecSupervisorSystemdUser},
		"it failed": {"exit 1", agentv1.ExecSupervisorSetsid},
	} {
		t.Run(name, func(t *testing.T) {
			home := setHome(t)
			fakeTools(t, map[string]string{"systemd-run": tc.script})
			userManager := func(e *executor) {
				e.selectSupervisor = func() string { return agentv1.ExecSupervisorSystemdUser }
			}
			launched := send(t, seal(t, detached("sh", "-c", "echo x >>count")), userManager)
			if launched.Supervisor != tc.want {
				t.Fatalf("supervisor = %q (%+v)", launched.Supervisor, launched.Refusal)
			}
			wantExit(t, waitState(t, agentv1.ExecStateExited), 0)
			if got := readFile(t, filepath.Join(home, "count")); got != "x\n" {
				t.Fatalf("count = %q", got)
			}
			if tc.want == agentv1.ExecSupervisorSystemdUser {
				options := strings.Fields(readFile(t, filepath.Join(home, "options")))
				for _, want := range []string{"--user", "--unit=machinarchy-exec-op-1-target-1", "--collect", "RuntimeMaxSec=90", "KillMode=control-group"} {
					if !slices.Contains(options, want) {
						t.Errorf("systemd-run options %q lack %q", options, want)
					}
				}
			}
		})
	}
}

func TestUnitNameFitsSystemd(t *testing.T) {
	long := strings.Repeat("a", agentv1.MaxIdentifierLength)
	if got := unitName(long, long); len(got) > 200 || got == unitName(long, long[1:]+"b") {
		t.Fatalf("unitName() = %q", got)
	}
}

func TestStatusReplyIsBounded(t *testing.T) {
	setHome(t)
	send(t, seal(t, detached("sh", "-c", "head -c 200000 /dev/zero; head -c 200000 /dev/zero >&2")))
	reply := waitState(t, agentv1.ExecStateExited)
	encoded, err := json.Marshal(reply)
	if err != nil || len(reply.Stdout.Data) != agentv1.ExecChunkBytes || len(encoded) > 100<<10 {
		t.Fatalf("%d bytes of stdout, %d encoded", len(reply.Stdout.Data), len(encoded))
	}
}

// A configured absolute root holds everything, beside the old runner's ops/.
func TestCustomStateRoot(t *testing.T) {
	home := setHome(t)
	// TempDir may hold characters a state root may not.
	root, err := os.MkdirTemp("/tmp", "mx-root-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	runner := filepath.Join(root, "ops", "op-1", "target-1")
	if err := os.MkdirAll(runner, 0o700); err != nil {
		t.Fatal(err)
	}
	custom := func(e *executor) { e.StateRoot = root }
	launched := send(t, seal(t, detached("true")), custom)
	if launched.Refusal != nil || launched.Existing {
		t.Fatalf("launch = %+v (%+v)", launched, launched.Refusal)
	}
	eventually(t, "the exit", func() bool {
		return send(t, seal(t, newRequest(agentv1.ExecActionStatus)), custom).State == agentv1.ExecStateExited
	})
	if !exists(filepath.Join(root, "exec", "ops", "op-1", "target-1", fileExit)) || exists(filepath.Join(home, ".local")) {
		t.Fatal("state is not under the configured root only")
	}
	if entries, err := os.ReadDir(runner); err != nil || len(entries) != 0 {
		t.Fatalf("the runner's directory changed: %v, %v", entries, err)
	}
}
