package ephemeral

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

var (
	controllerKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
	otherKey      = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{2}, ed25519.SeedSize))
	commandCount  struct {
		sync.Mutex
		n int
	}
)

func nextCommandID() string {
	commandCount.Lock()
	defer commandCount.Unlock()
	commandCount.n++
	return fmt.Sprintf("cmd-%d", commandCount.n)
}

// setHome gives a test its own HOME, and so its own default state root.
func setHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	return home
}

func newRequest(action agentv1.ExecAction) *agentv1.ExecRequest {
	now := time.Now().UTC()
	return &agentv1.ExecRequest{
		ProtocolVersion: agentv1.ProtocolVersion, CommandID: nextCommandID(), HostID: "host-1", OperationID: "op-1",
		TargetID: "target-1", Attempt: 1, Action: action, IssuedAt: now, ExpiresAt: now.Add(time.Minute),
	}
}

func execRequest(argv ...string) *agentv1.ExecRequest {
	input, _ := json.Marshal(agentv1.ExecRunInput{Argv: argv})
	request := newRequest(agentv1.ExecActionLaunch)
	request.Launch = &agentv1.ExecLaunch{Task: agentv1.TaskExecRun, Input: input, TimeoutSeconds: 30}
	return request
}

func seal(t *testing.T, request *agentv1.ExecRequest) []byte {
	t.Helper()
	input, err := agentv1.SealExec(controllerKey, request)
	if err != nil {
		t.Fatal(err)
	}
	return input
}

// rawBody signs a body that the protocol package would not produce.
type rawBody []byte

func (rawBody) Validate() error                { return nil }
func (b rawBody) MarshalJSON() ([]byte, error) { return b, nil }

func sealRaw(t *testing.T, kind agentv1.Kind, body []byte) []byte {
	t.Helper()
	envelope, err := agentv1.Seal(controllerKey, kind, rawBody(body))
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte(agentv1.EncodePublicKey(controllerKey.Public().(ed25519.PublicKey))+"\n"), envelope...)
}

// testExecutor behaves as on a supported host with short waits.
func testExecutor(input []byte, stdout io.Writer) *executor {
	e := newExecutor(Options{HostID: "host-1", Version: "v-test", Stdin: bytes.NewReader(input), Stdout: stdout})
	e.supported = true
	e.killGrace = 300 * time.Millisecond
	e.keepAlive = 20 * time.Millisecond
	e.selectSupervisor = func() string { return agentv1.ExecSupervisorSetsid }
	return e
}

type syncBuffer struct {
	sync.Mutex
	bytes.Buffer
}

func (b *syncBuffer) Write(data []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.Buffer.Write(data)
}

func parse(t *testing.T, output []byte) agentv1.ExecReply {
	t.Helper()
	reply, err := agentv1.ParseExecReply(output)
	if err != nil {
		t.Fatalf("ParseExecReply(%q) = %v", output, err)
	}
	return reply
}

func send(t *testing.T, input []byte, configure ...func(*executor)) agentv1.ExecReply {
	t.Helper()
	out := &syncBuffer{}
	e := testExecutor(input, out)
	for _, change := range configure {
		change(e)
	}
	if code := e.run(); code != ExitReplied {
		t.Errorf("run() = %d, output %q", code, out.String())
	}
	return parse(t, out.Bytes())
}

func wantRefusal(t *testing.T, name string, reply agentv1.ExecReply, code string) {
	t.Helper()
	if reply.Refusal == nil || reply.Refusal.Code != code {
		t.Errorf("%s: refusal = %+v (state %q), want %s", name, reply.Refusal, reply.State, code)
	}
}

func wantExit(t *testing.T, reply agentv1.ExecReply, code int) {
	t.Helper()
	if reply.Refusal != nil || reply.State != agentv1.ExecStateExited || reply.ExitCode == nil || *reply.ExitCode != code {
		t.Fatalf("reply = %+v (refusal %+v, stderr %q), want exit %d", reply, reply.Refusal, streamText(reply.Stderr), code)
	}
}

func streamText(stream *agentv1.ExecStream) string {
	if stream == nil {
		return ""
	}
	return string(stream.Data) + string(stream.Tail)
}

func TestAttachedRun(t *testing.T) {
	home := setHome(t)
	t.Setenv("MARKER", "inherited")
	t.Setenv("PATH", "/usr/bin")
	reply := send(t, seal(t, execRequest("sh", "-c",
		`pwd; echo "$MARKER"; echo "$PATH"; umask; cat; ps -o pgid= -p $$ | tr -d ' '; echo $$; echo oops >&2; exit 3`)))
	wantExit(t, reply, 3)
	lines := strings.Split(streamText(reply.Stdout), "\n")
	if len(lines) < 6 || lines[0] != home || lines[1] != "inherited" || lines[2] != "/usr/bin:"+fallbackPath ||
		lines[3] != "0077" || lines[4] != lines[5] {
		t.Fatalf("stdout = %q", lines)
	}
	if streamText(reply.Stderr) != "oops\n" || reply.TimedOut || reply.Cancelled || reply.ExecutorVersion != "v-test" {
		t.Fatalf("reply = %+v", reply)
	}
}

// argv reaches execve as it is: nothing is expanded or split.
func TestNoShellIsAdded(t *testing.T) {
	setHome(t)
	reply := send(t, seal(t, execRequest("printf", "%s|", "$HOME", "a b", "; rm -rf x", "*")))
	wantExit(t, reply, 0)
	if got := streamText(reply.Stdout); got != "$HOME|a b|; rm -rf x|*|" {
		t.Fatalf("stdout = %q", got)
	}
}

func TestExitCodes(t *testing.T) {
	home := setHome(t)
	plain := filepath.Join(home, "plain")
	script := filepath.Join(home, "script")
	for path, mode := range map[string]os.FileMode{plain: 0o600, script: 0o700} {
		if err := os.WriteFile(path, []byte("echo no shebang\n"), mode); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		argv []string
		code int
	}{
		"not in PATH":        {[]string{"no-such-program-here"}, 127},
		"no such file":       {[]string{"/no/such/file"}, 127},
		"not executable":     {[]string{plain}, 126},
		"script, no shebang": {[]string{script}, 126},
		"relative to home":   {[]string{"./plain"}, 126},
		"killed by signal":   {[]string{"sh", "-c", "kill -KILL $$"}, 137},
	} {
		t.Run(name, func(t *testing.T) { wantExit(t, send(t, seal(t, execRequest(tc.argv...))), tc.code) })
	}
}

func TestTimeoutSendsTermThenKill(t *testing.T) {
	setHome(t)
	for name, tc := range map[string]struct {
		script string
		code   int
	}{
		"obeys TERM":   {"sleep 30", 143},
		"ignores TERM": {"trap '' TERM; sleep 30", 137},
	} {
		t.Run(name, func(t *testing.T) {
			request := execRequest("sh", "-c", tc.script)
			request.Launch.TimeoutSeconds = 1
			start := time.Now()
			reply := send(t, seal(t, request))
			wantExit(t, reply, tc.code)
			if !reply.TimedOut || reply.Cancelled || time.Since(start) > 10*time.Second {
				t.Fatalf("reply = %+v after %s", reply, time.Since(start))
			}
		})
	}
}

// A member of the process group that ignores TERM is killed although the
// program itself has already exited.
func TestTimeoutKillsTheWholeGroup(t *testing.T) {
	home := setHome(t)
	marker := filepath.Join(home, "survived")
	request := execRequest("sh", "-c", `(trap '' TERM; sleep 3; touch survived) & sleep 30`)
	request.Launch.TimeoutSeconds = 1
	wantExit(t, send(t, seal(t, request)), 143)
	time.Sleep(3 * time.Second)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a background process outlived the timeout: %v", err)
	}
}

func TestBackgroundProcessDoesNotHoldTheReply(t *testing.T) {
	setHome(t)
	start := time.Now()
	reply := send(t, seal(t, execRequest("sh", "-c", "sleep 20 & echo done")))
	wantExit(t, reply, 0)
	if time.Since(start) > 10*time.Second || streamText(reply.Stdout) != "done\n" {
		t.Fatalf("stdout %q after %s", streamText(reply.Stdout), time.Since(start))
	}
}

func TestSessionEndStopsTheProgram(t *testing.T) {
	home := setHome(t)
	t.Run("signal", func(t *testing.T) {
		stop := make(chan struct{})
		time.AfterFunc(300*time.Millisecond, func() { close(stop) })
		reply := send(t, seal(t, execRequest("sleep", "30")), func(e *executor) { e.Stop = stop })
		wantExit(t, reply, 143)
		if !reply.Cancelled || reply.TimedOut {
			t.Fatalf("reply = %+v", reply)
		}
	})
	t.Run("stdout closed", func(t *testing.T) {
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		_ = reader.Close()
		defer func() { _ = writer.Close() }()
		start := time.Now()
		e := testExecutor(seal(t, execRequest("sleep", "30")), writer)
		if code := e.run(); code != ExitNoReply || time.Since(start) > 10*time.Second {
			t.Fatalf("run() = %d after %s", code, time.Since(start))
		}
		log, err := os.ReadFile(filepath.Join(home, ".local", "state", "machinarchy", "exec", "tasks.log"))
		if err != nil || strings.Count(string(log), "outcome=cancelled") != 2 {
			t.Fatalf("task log %q, %v", log, err)
		}
	})
}

func TestCaptureKeepsHeadAndTail(t *testing.T) {
	total := make([]byte, 3*agentv1.MaxExecAttachedStreamBytes+11)
	for i := range total {
		total[i] = byte(i % 251)
	}
	for _, size := range []int{0, 10, agentv1.ExecHeadBytes, agentv1.ExecHeadBytes + 5, agentv1.MaxExecAttachedStreamBytes,
		agentv1.MaxExecAttachedStreamBytes + 1, len(total)} {
		for _, step := range []int{1000, 4093, tailBytes + 7} {
			c := &capture{}
			for rest := total[:size]; len(rest) > 0; {
				take := min(step, len(rest))
				_, _ = c.Write(rest[:take])
				rest = rest[take:]
			}
			stream := c.stream()
			if size <= agentv1.MaxExecAttachedStreamBytes {
				if !bytes.Equal(stream.Data, total[:size]) || stream.Dropped != 0 || len(stream.Tail) != 0 {
					t.Fatalf("size %d step %d: %d+%d bytes, dropped %d", size, step, len(stream.Data), len(stream.Tail), stream.Dropped)
				}
				continue
			}
			if !bytes.Equal(stream.Data, total[:agentv1.ExecHeadBytes]) || !bytes.Equal(stream.Tail, total[size-tailBytes:size]) ||
				stream.Dropped != int64(size-agentv1.MaxExecAttachedStreamBytes) || stream.Size != int64(size) {
				t.Fatalf("size %d step %d: wrong head or tail, dropped %d", size, step, stream.Dropped)
			}
		}
	}
}

func TestLargeOutputFitsTheReply(t *testing.T) {
	setHome(t)
	reply := send(t, seal(t, execRequest("sh", "-c",
		"head -c 1000000 /dev/zero; head -c 1000000 /dev/zero >&2")))
	wantExit(t, reply, 0)
	if reply.Stdout.Size != 1000000 || reply.Stderr.Dropped != 1000000-agentv1.MaxExecAttachedStreamBytes {
		t.Fatalf("stdout %d, stderr dropped %d", reply.Stdout.Size, reply.Stderr.Dropped)
	}
}

func TestSystemFacts(t *testing.T) {
	setHome(t)
	request := newRequest(agentv1.ExecActionLaunch)
	request.Launch = &agentv1.ExecLaunch{Task: agentv1.CapabilitySystemFacts, Input: json.RawMessage(`{}`), TimeoutSeconds: 30}
	reply := send(t, seal(t, request))
	wantExit(t, reply, 0)
	var facts agentv1.SystemFacts
	if err := json.Unmarshal(reply.Output, &facts); err != nil || facts.Agent.Version != "v-test" {
		t.Fatalf("output %s, %v", reply.Output, err)
	}
}

func TestOnlyTwoTasks(t *testing.T) {
	setHome(t)
	for _, task := range []string{agentv1.CapabilityRuntimeInfo, agentv1.CapabilityServiceStatus,
		agentv1.CapabilityServiceControl, agentv1.CapabilitySystemPackages, "exec.shell", "config.file"} {
		request := execRequest("true")
		request.Launch.Task = task
		wantRefusal(t, task, send(t, seal(t, request)), agentv1.RefusalUnknownTask)
	}
	for name, change := range map[string]func(*agentv1.ExecLaunch){
		"no argv":       func(l *agentv1.ExecLaunch) { l.Input = json.RawMessage(`{"argv":[]}`) },
		"unknown field": func(l *agentv1.ExecLaunch) { l.Input = json.RawMessage(`{"argv":["true"],"shell":true}`) },
		"NUL":           func(l *agentv1.ExecLaunch) { l.Input = json.RawMessage(`{"argv":["true","a\u0000"]}`) },
		"facts with input": func(l *agentv1.ExecLaunch) {
			l.Task, l.Input = agentv1.CapabilitySystemFacts, json.RawMessage(`{"a":1}`)
		},
		"detached facts": func(l *agentv1.ExecLaunch) {
			l.Task, l.Input, l.Detach = agentv1.CapabilitySystemFacts, json.RawMessage(`{}`), true
		},
	} {
		request := execRequest("true")
		change(request.Launch)
		wantRefusal(t, name, send(t, seal(t, request)), agentv1.RefusalInvalidRequest)
	}
}

func TestRefusals(t *testing.T) {
	home := setHome(t)
	marker := filepath.Join(home, "ran")
	touch := func() *agentv1.ExecRequest { return execRequest("touch", marker) }
	body := func(change func(map[string]any)) []byte {
		encoded, err := json.Marshal(touch())
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]any{}
		if err := json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		change(fields)
		encoded, err = json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return sealRaw(t, agentv1.KindExecRequest, encoded)
	}
	// The key line names a key that did not sign the envelope.
	forged := seal(t, touch())
	_, envelope, err := agentv1.SplitExecInput(forged)
	if err != nil {
		t.Fatal(err)
	}
	forged = append([]byte(agentv1.EncodePublicKey(otherKey.Public().(ed25519.PublicKey))+"\n"), envelope...)

	command, err := json.Marshal(agentv1.Command{ProtocolVersion: 1, CommandID: "c", AgentID: "host-1",
		Type: agentv1.CommandOperationRequest, IssuedAt: time.Now(), ExpiresAt: time.Now().Add(time.Minute),
		OperationID: "op", Capability: agentv1.TaskExecRun, Input: json.RawMessage(`{"argv":["true"]}`), TimeoutMillis: 1000})
	if err != nil {
		t.Fatal(err)
	}
	wrongHost, expired, future := touch(), touch(), touch()
	wrongHost.HostID = "host-2"
	expired.IssuedAt, expired.ExpiresAt = time.Now().Add(-10*time.Minute), time.Now().Add(-time.Second)
	future.IssuedAt, future.ExpiresAt = time.Now().Add(agentv1.MaxClockSkew+time.Minute), time.Now().Add(10*time.Minute)
	trailing := append(seal(t, touch()), []byte("{}")...)
	newer := bytes.Replace(seal(t, touch()), []byte(`"v":1`), []byte(`"v":2`), 1)

	for name, tc := range map[string]struct {
		input []byte
		code  string
	}{
		"wrong signature":     {forged, agentv1.RefusalBadSignature},
		"command kind":        {sealRaw(t, agentv1.KindCommand, command), agentv1.RefusalInvalidRequest},
		"wrong host":          {seal(t, wrongHost), agentv1.RefusalWrongTarget},
		"expired":             {seal(t, expired), agentv1.RefusalExpired},
		"future":              {seal(t, future), agentv1.RefusalClockSkew},
		"empty":               {nil, agentv1.RefusalInvalidRequest},
		"oversized":           {append(seal(t, touch()), bytes.Repeat([]byte(" "), agentv1.MaxCommandMessageBytes)...), agentv1.RefusalInvalidRequest},
		"trailing data":       {trailing, agentv1.RefusalInvalidRequest},
		"newer envelope":      {newer, agentv1.RefusalUnsupportedVersion},
		"newer body":          {body(func(f map[string]any) { f["protocol_version"] = 2 }), agentv1.RefusalUnsupportedVersion},
		"unknown field":       {body(func(f map[string]any) { f["root"] = true }), agentv1.RefusalInvalidRequest},
		"command traversal":   {body(func(f map[string]any) { f["command_id"] = "../../x" }), agentv1.RefusalInvalidRequest},
		"operation traversal": {body(func(f map[string]any) { f["operation_id"] = ".." }), agentv1.RefusalInvalidRequest},
		"target traversal":    {body(func(f map[string]any) { f["target_id"] = "a/../../b" }), agentv1.RefusalInvalidRequest},
		"host traversal":      {body(func(f map[string]any) { f["host_id"] = "../host-1" }), agentv1.RefusalInvalidRequest},
	} {
		wantRefusal(t, name, send(t, tc.input), tc.code)
	}
	unsupported := send(t, seal(t, touch()), func(e *executor) { e.supported = false })
	wantRefusal(t, "platform", unsupported, agentv1.RefusalUnsupportedHost)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused request ran: %v", err)
	}
}

func TestBadArgumentsAreRefused(t *testing.T) {
	setHome(t)
	for name, change := range map[string]func(*executor){
		"relative root":   func(e *executor) { e.StateRoot = "state" },
		"root traversal":  func(e *executor) { e.StateRoot = "/var/../etc" },
		"root characters": func(e *executor) { e.StateRoot = "/tmp/a b" },
		"no host":         func(e *executor) { e.HostID = "" },
		"host traversal":  func(e *executor) { e.HostID = "../x" },
	} {
		out := &syncBuffer{}
		e := testExecutor(seal(t, execRequest("true")), out)
		change(e)
		if code := e.run(); code != ExitUsage {
			t.Errorf("%s: run() = %d", name, code)
		}
		wantRefusal(t, name, parse(t, out.Bytes()), agentv1.RefusalInvalidRequest)
	}
}

func TestReplayIsRefused(t *testing.T) {
	home := setHome(t)
	request := execRequest("sh", "-c", "echo x >>count")
	input := seal(t, request)
	wantExit(t, send(t, input), 0)
	wantRefusal(t, "replay", send(t, input), agentv1.RefusalReplayed)
	if got, err := os.ReadFile(filepath.Join(home, "count")); err != nil || string(got) != "x\n" {
		t.Fatalf("count = %q, %v", got, err)
	}
}

func TestConcurrentReplayRunsOnce(t *testing.T) {
	home := setHome(t)
	input := seal(t, execRequest("sh", "-c", "echo x >>count"))
	replies := make([]agentv1.ExecReply, 12)
	var wait sync.WaitGroup
	for i := range replies {
		wait.Go(func() { replies[i] = send(t, input) })
	}
	wait.Wait()
	ran := 0
	for _, reply := range replies {
		if reply.Refusal == nil {
			ran++
			continue
		}
		wantRefusal(t, "concurrent replay", reply, agentv1.RefusalReplayed)
	}
	if got, _ := os.ReadFile(filepath.Join(home, "count")); ran != 1 || string(got) != "x\n" {
		t.Fatalf("%d replies ran, count = %q", ran, got)
	}
}

func TestLedgerIsPrunedAndBounded(t *testing.T) {
	setHome(t)
	dir, err := openStateDir("")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := dir.recordCommand("old", now.Add(time.Minute), now); err != nil {
		t.Fatal(err)
	}
	// Still refused while the clock skew could make the request valid.
	later := now.Add(time.Minute + agentv1.MaxClockSkew - time.Second)
	if err := dir.recordCommand("old", later, later); !errors.Is(err, os.ErrExist) {
		t.Fatalf("recordCommand() = %v", err)
	}
	later = now.Add(time.Minute + agentv1.MaxClockSkew + time.Second)
	if err := dir.recordCommand("new", later.Add(time.Minute), later); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir.ledgerDir(), "old")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired entry kept: %v", err)
	}
	for i := range maxLedgerEntries - 1 {
		path := filepath.Join(dir.ledgerDir(), fmt.Sprintf("fill-%d", i))
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, later.Add(time.Hour), later.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := dir.recordCommand("one-more", later.Add(time.Minute), later); !errors.Is(err, errLedgerFull) {
		t.Fatalf("recordCommand() on a full ledger = %v", err)
	}
}

func TestStateIsOwnerOnlyAndLogHasNoArguments(t *testing.T) {
	home := setHome(t)
	root := filepath.Join(home, ".local", "state", "machinarchy")
	// Others lose write access to a root left too open; what is below is 0700.
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o775); err != nil {
		t.Fatal(err)
	}
	wantExit(t, send(t, seal(t, execRequest("echo", "secret-argument"))), 0)
	wantExit(t, send(t, seal(t, execRequest("false"))), 1)
	if info, err := os.Stat(root); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("root = %v, %v", info.Mode(), err)
	}
	err := filepath.Walk(filepath.Join(root, "exec"), func(path string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s has mode %v", path, info.Mode())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(filepath.Join(root, "exec", "tasks.log"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], " task=exec.run operation=op-1 outcome=succeeded") ||
		!strings.HasSuffix(lines[1], " outcome=failed") || strings.Contains(string(log), "secret") {
		t.Fatalf("task log = %q", log)
	}
}

func TestStateSubdirectoryMustNotBeASymlink(t *testing.T) {
	home := setHome(t)
	root := filepath.Join(home, ".local", "state", "machinarchy")
	elsewhere := filepath.Join(home, "elsewhere")
	for _, path := range []string{root, elsewhere} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(elsewhere, filepath.Join(root, "exec")); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, "symlink", send(t, seal(t, execRequest("true"))), agentv1.RefusalUnavailable)
}

func TestSharedStateRootIsRefusedUnchanged(t *testing.T) {
	setHome(t)
	shared := filepath.Join(os.Getenv("HOME"), "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o777|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	if _, err := openStateDir(shared); err == nil {
		t.Fatal("a shared directory was accepted")
	}
	if info, err := os.Stat(shared); err != nil || info.Mode().Perm() != 0o777 {
		t.Fatalf("mode = %v, %v", info.Mode(), err)
	}
}

// Output written before a cancel is not lost to it.
func TestCancelKeepsOutput(t *testing.T) {
	setHome(t)
	for range 5 {
		stop := make(chan struct{})
		time.AfterFunc(200*time.Millisecond, func() { close(stop) })
		reply := send(t, seal(t, execRequest("sh", "-c", "head -c 100000 /dev/zero; exec sleep 30")),
			func(e *executor) { e.Stop = stop })
		if !reply.Cancelled || reply.Stdout.Size != 100000 {
			t.Fatalf("cancelled %v, %d bytes", reply.Cancelled, reply.Stdout.Size)
		}
	}
}
