package rootexec

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/forward"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

var (
	controllerKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
	otherKey      = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{2}, ed25519.SeedSize))
	sequence      atomic.Int64
)

const everyTask = "# test\nexec.run\nsystem.facts\nexecutor.probe\nexecutor.upgrade\n"

type host struct {
	t       *testing.T
	service *Service
	dir     string
	client  forward.Client
	served  chan error
}

// newHost serves a real socket with a configuration owned by the test user.
func newHost(t *testing.T, change ...func(*Service)) *host {
	t.Helper()
	// Short: a Unix socket path is limited to about 100 bytes.
	dir, err := os.MkdirTemp("", "mx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	h := &host{t: t, dir: dir, served: make(chan error, 64)}
	service := New("v-test", nil)
	service.configDir, service.stateDir = filepath.Join(dir, "etc"), filepath.Join(dir, "state")
	service.binary = filepath.Join(dir, "executor")
	service.owner = uint32(os.Getuid())
	service.allowPeer = func(*net.UnixConn) bool { return true }
	service.killGrace, service.keepAlive = 300*time.Millisecond, 20*time.Millisecond
	service.readTimeout = 2 * time.Second
	for _, apply := range change {
		apply(service)
	}
	h.service = service
	if err := os.Mkdir(service.configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	h.config("trusted-keys", agentv1.EncodePublicKey(controllerKey.Public().(ed25519.PublicKey))+"\n")
	h.config("host-id", "host-1\n")
	h.config("allow", everyTask)
	h.write(service.binary, "old build", 0o755)

	listener, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				h.served <- service.Serve(conn.(*net.UnixConn))
			}()
		}
	}()
	h.client = forward.Client{Path: filepath.Join(dir, "s")}
	return h
}

func (h *host) write(path, content string, mode os.FileMode) {
	h.t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) config(name, content string) {
	h.write(filepath.Join(h.service.configDir, name), content, 0o644)
}

func (h *host) send(envelope []byte, task string) agentv1.ExecReply {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	reply, err := h.client.Forward(ctx, envelope, task, nil)
	if err != nil {
		h.t.Fatalf("Forward() = %v", err)
	}
	return reply
}

func execRequest(task, input string) *agentv1.ExecRequest {
	now := time.Now().UTC()
	return &agentv1.ExecRequest{
		ProtocolVersion: 1, CommandID: fmt.Sprintf("cmd-%d", sequence.Add(1)), HostID: "host-1", OperationID: "op-1",
		TargetID: "target-1", Attempt: 1, Action: agentv1.ExecActionLaunch, IssuedAt: now, ExpiresAt: now.Add(time.Minute),
		Privileged: true,
		Launch:     &agentv1.ExecLaunch{Task: task, Input: json.RawMessage(input), TimeoutSeconds: 30},
	}
}

func command(task, input string) *agentv1.Command {
	now := time.Now().UTC()
	return &agentv1.Command{
		ProtocolVersion: 1, CommandID: fmt.Sprintf("cmd-%d", sequence.Add(1)), AgentID: "agent-1",
		Type: agentv1.CommandOperationRequest, IssuedAt: now, ExpiresAt: now.Add(time.Minute), OperationID: "op-1",
		Capability: task, Input: json.RawMessage(input), TimeoutMillis: 30_000, Privileged: true, HostID: "host-1",
	}
}

// touch asks, as root would, for a program that leaves a marker.
func touch(marker string) *agentv1.ExecRequest {
	input, _ := json.Marshal(agentv1.ExecRunInput{Argv: []string{"sh", "-c", `echo ran > "$0"`, marker}})
	return execRequest(agentv1.TaskExecRun, string(input))
}

func seal(t *testing.T, key ed25519.PrivateKey, kind agentv1.Kind, body agentv1.Body) []byte {
	t.Helper()
	envelope, err := agentv1.Seal(key, kind, body)
	if err != nil {
		t.Fatal(err)
	}
	return envelope
}

type rawBody []byte

func (rawBody) Validate() error                { return nil }
func (b rawBody) MarshalJSON() ([]byte, error) { return b, nil }

// withField signs a body with one more field than the protocol has.
func withField(t *testing.T, body any, name, value string) []byte {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	extended := fmt.Sprintf(`%s,%q:%q}`, encoded[:len(encoded)-1], name, value)
	return seal(t, controllerKey, agentv1.KindExecRequest, rawBody(extended))
}

func TestRunsAllowedTasks(t *testing.T) {
	h := newHost(t)
	marker := filepath.Join(h.dir, "marker")
	reply := h.send(seal(t, controllerKey, agentv1.KindExecRequest, touch(marker)), agentv1.TaskExecRun)
	if reply.Refusal != nil || reply.State != agentv1.ExecStateExited || *reply.ExitCode != 0 {
		t.Fatalf("exec.run: %+v", reply)
	}
	if content, err := os.ReadFile(marker); err != nil || string(content) != "ran\n" {
		t.Fatalf("marker = %q, %v", content, err)
	}

	request := command(agentv1.TaskExecutorProbe, `{}`)
	reply = h.send(seal(t, controllerKey, agentv1.KindCommand, request), agentv1.TaskExecutorProbe)
	var probe agentv1.ExecutorProbe
	if reply.Refusal != nil || json.Unmarshal(reply.Output, &probe) != nil || probe.ExecutorVersion != "v-test" {
		t.Fatalf("executor.probe: %+v", reply)
	}
	if content, err := os.ReadFile(filepath.Join(h.service.stateDir, "probe")); err != nil || string(content) != request.CommandID+"\n" {
		t.Fatalf("probe file = %q, %v", content, err)
	}

	reply = h.send(seal(t, controllerKey, agentv1.KindExecRequest, execRequest(agentv1.CapabilitySystemFacts, `{}`)), agentv1.CapabilitySystemFacts)
	if reply.Refusal != nil || len(reply.Output) == 0 {
		t.Fatalf("system.facts: %+v", reply)
	}
	log, err := os.ReadFile(filepath.Join(h.service.stateDir, "exec", "tasks.log"))
	if err != nil || !strings.Contains(string(log), "task=exec.run operation=op-1 outcome=succeeded") || strings.Contains(string(log), "echo") {
		t.Fatalf("task log = %q, %v", log, err)
	}
}

func TestProgramGetsAFixedEnvironment(t *testing.T) {
	t.Setenv("REMOTE_ADDR", "chosen-by-the-caller")
	t.Setenv("MACHINARCHY_TEST", "from-the-service")
	h := newHost(t)
	request := execRequest(agentv1.TaskExecRun, `{"argv":["env"]}`)
	reply := h.send(seal(t, controllerKey, agentv1.KindExecRequest, request), agentv1.TaskExecRun)
	if reply.Stdout == nil {
		t.Fatalf("reply = %+v", reply)
	}
	got := strings.Split(strings.TrimSpace(string(reply.Stdout.Data)), "\n")
	slices.Sort(got)
	var names []string
	for _, entry := range got {
		name, _, _ := strings.Cut(entry, "=")
		names = append(names, name)
	}
	// A shell-less env prints only what it was given.
	if want := []string{"HOME", "LANG", "LOGNAME", "PATH", "USER"}; !slices.Equal(names, want) {
		t.Fatalf("environment = %q", got)
	}
}

func TestRefusalsRunNothing(t *testing.T) {
	type attempt struct {
		code     string
		envelope func(t *testing.T, marker string) []byte
		host     func(h *host)
		service  func(*Service) // set before the host serves
	}
	signed := func(change func(*agentv1.ExecRequest)) func(*testing.T, string) []byte {
		return func(t *testing.T, marker string) []byte {
			request := touch(marker)
			change(request)
			return seal(t, controllerKey, agentv1.KindExecRequest, request)
		}
	}
	valid := signed(func(*agentv1.ExecRequest) {})
	cases := map[string]attempt{
		"wrong signature": {code: agentv1.RefusalBadSignature, envelope: func(t *testing.T, marker string) []byte {
			return seal(t, otherKey, agentv1.KindExecRequest, touch(marker))
		}},
		"caller outside the group": {code: agentv1.CodePrivilegedExecutorDenied, envelope: valid,
			service: func(s *Service) { s.allowPeer = func(*net.UnixConn) bool { return false } }},
		"wrong target": {code: agentv1.RefusalWrongTarget, envelope: signed(func(r *agentv1.ExecRequest) { r.HostID = "host-2" })},
		"expired": {code: agentv1.RefusalExpired, envelope: signed(func(r *agentv1.ExecRequest) {
			r.IssuedAt, r.ExpiresAt = r.IssuedAt.Add(-time.Hour), r.ExpiresAt.Add(-time.Hour)
		})},
		"issued in the future": {code: agentv1.RefusalClockSkew, envelope: signed(func(r *agentv1.ExecRequest) {
			r.IssuedAt, r.ExpiresAt = r.IssuedAt.Add(time.Hour), r.ExpiresAt.Add(time.Hour)
		})},
		"task not in the allow list": {code: agentv1.CodeTaskNotAllowed, envelope: valid,
			host: func(h *host) { h.config("allow", "# exec.run\nsystem.facts\n") }},
		"empty allow list": {code: agentv1.CodeTaskNotAllowed, envelope: valid, host: func(h *host) { h.config("allow", "") }},
		"no allow list": {code: agentv1.CodeTaskNotAllowed, envelope: valid,
			host: func(h *host) { _ = os.Remove(filepath.Join(h.service.configDir, "allow")) }},
		"allow list others can write": {code: agentv1.CodeTaskNotAllowed, envelope: valid,
			host: func(h *host) { h.write(filepath.Join(h.service.configDir, "allow"), everyTask, 0o666) }},
		"allow list is a link": {code: agentv1.CodeTaskNotAllowed, envelope: valid, host: func(h *host) {
			target := filepath.Join(h.dir, "list")
			h.write(target, everyTask, 0o644)
			_ = os.Remove(filepath.Join(h.service.configDir, "allow"))
			if err := os.Symlink(target, filepath.Join(h.service.configDir, "allow")); err != nil {
				h.t.Fatal(err)
			}
		}},
		"configuration of another owner": {code: agentv1.RefusalUnavailable, envelope: valid,
			service: func(s *Service) { s.owner++ }},
		"trusted keys others can write": {code: agentv1.RefusalUnavailable, envelope: valid, host: func(h *host) {
			h.write(filepath.Join(h.service.configDir, "trusted-keys"), "x", 0o664)
		}},
		"configuration directory others can write": {code: agentv1.RefusalUnavailable, envelope: valid,
			host: func(h *host) { _ = os.Chmod(h.service.configDir, 0o777) }},
		"no host ID": {code: agentv1.RefusalUnavailable, envelope: valid,
			host: func(h *host) { _ = os.Remove(filepath.Join(h.service.configDir, "host-id")) }},
		"signed for an unprivileged run": {code: agentv1.RefusalInvalidRequest,
			envelope: signed(func(r *agentv1.ExecRequest) { r.Privileged = false })},
		"detached": {code: agentv1.RefusalInvalidRequest,
			envelope: signed(func(r *agentv1.ExecRequest) { r.Launch.Detach = true })},
		"status": {code: agentv1.RefusalInvalidRequest,
			envelope: signed(func(r *agentv1.ExecRequest) { r.Action, r.Launch = agentv1.ExecActionStatus, nil })},
		"caller supplies a key": {code: agentv1.RefusalInvalidRequest, envelope: func(t *testing.T, marker string) []byte {
			input, err := agentv1.SealExec(otherKey, touch(marker))
			if err != nil {
				t.Fatal(err)
			}
			// The first line, where ephemeral mode has the key, is all that is read.
			line, _, _ := bytes.Cut(input, []byte("\n"))
			return []byte(`{"key":"` + string(line) + `"}`)
		}},
		"caller supplies a state path": {code: agentv1.RefusalInvalidRequest, envelope: func(t *testing.T, marker string) []byte {
			return withField(t, touch(marker), "state_root", filepath.Dir(marker))
		}},
		"caller supplies an allow list": {code: agentv1.RefusalInvalidRequest, envelope: func(t *testing.T, marker string) []byte {
			return withField(t, touch(marker), "allow", "exec.run")
		}},
		"another message kind": {code: agentv1.RefusalInvalidRequest, envelope: func(t *testing.T, _ string) []byte {
			return seal(t, controllerKey, agentv1.KindResult, rawBody(`{}`))
		}},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHost(t, func(s *Service) {
				if test.service != nil {
					test.service(s)
				}
			})
			if test.host != nil {
				test.host(h)
			}
			marker := filepath.Join(h.dir, "marker")
			envelope := test.envelope(t, marker)
			reply := h.send(envelope, agentv1.TaskExecRun)
			if reply.Refusal == nil || reply.Refusal.Code != test.code {
				t.Fatalf("reply = %+v (%+v), want %s", reply, reply.Refusal, test.code)
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("a refused task ran")
			}
		})
	}
}

func TestReplayIsRefused(t *testing.T) {
	h := newHost(t)
	marker := filepath.Join(h.dir, "marker")
	envelope := seal(t, controllerKey, agentv1.KindExecRequest, touch(marker))
	if reply := h.send(envelope, agentv1.TaskExecRun); reply.Refusal != nil {
		t.Fatalf("first: %+v", reply.Refusal)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	reply := h.send(envelope, agentv1.TaskExecRun)
	if reply.Refusal == nil || reply.Refusal.Code != agentv1.RefusalReplayed {
		t.Fatalf("replay: %+v", reply)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a replayed task ran")
	}
}

// The resident agent signs nothing, but must never get a command as root.
func TestCommandsCannotRunPrograms(t *testing.T) {
	h := newHost(t)
	marker := filepath.Join(h.dir, "marker")
	input, _ := json.Marshal(agentv1.ExecRunInput{Argv: []string{"touch", marker}})
	for task, body := range map[string]string{agentv1.TaskExecRun: string(input), agentv1.CapabilityServiceControl: `{}`} {
		reply := h.send(seal(t, controllerKey, agentv1.KindCommand, command(task, body)), task)
		if reply.Refusal == nil || reply.Refusal.Code != agentv1.RefusalUnknownTask {
			t.Fatalf("%s: %+v", task, reply)
		}
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a command ran a program")
	}
}

func TestOversizedAndUnterminatedRequests(t *testing.T) {
	for name, input := range map[string][]byte{
		"oversized":    append(bytes.Repeat([]byte("a"), agentv1.MaxCommandMessageBytes+1), '\n'),
		"unterminated": []byte(`{"v":1`),
		"empty":        nil,
	} {
		h := newHost(t)
		conn, err := net.Dial("unix", h.client.Path)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			_, _ = conn.Write(input)
			_ = conn.(*net.UnixConn).CloseWrite()
		}()
		output, _ := io.ReadAll(conn)
		_ = conn.Close()
		reply, err := agentv1.ParseExecReply(output)
		if err != nil || reply.Refusal == nil || reply.Refusal.Code != agentv1.RefusalInvalidRequest {
			t.Errorf("%s: %q, %v", name, output, err)
		}
	}
}

func TestClosedConnectionStopsTheProgram(t *testing.T) {
	h := newHost(t)
	started, finished := filepath.Join(h.dir, "started"), filepath.Join(h.dir, "finished")
	input, _ := json.Marshal(agentv1.ExecRunInput{Argv: []string{"sh", "-c", `touch "$0"; sleep 20; touch "$1"`, started, finished}})
	envelope := seal(t, controllerKey, agentv1.KindExecRequest, execRequest(agentv1.TaskExecRun, string(input)))
	ctx, cancel := context.WithCancel(context.Background())
	lost := make(chan error, 1)
	go func() {
		_, err := h.client.Forward(ctx, envelope, agentv1.TaskExecRun, nil)
		lost <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for _, err := os.Stat(started); err != nil; _, err = os.Stat(started) {
		if time.Now().After(deadline) {
			t.Fatal("the program did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-lost; !errors.Is(err, forward.ErrReplyLost) {
		t.Fatalf("Forward() = %v", err)
	}
	select {
	case <-h.served:
	case <-time.After(5 * time.Second):
		t.Fatal("the service did not stop the program")
	}
	if _, err := os.Stat(finished); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the program ran to its end")
	}
}

func TestUpgrade(t *testing.T) {
	build := strings.Repeat("new build ", 1<<17) // larger than socket buffers
	sum := sha256.Sum256([]byte(build))
	good := agentv1.ExecutorUpgradeInput{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(build))}
	send := func(h *host, input agentv1.ExecutorUpgradeInput, content string) agentv1.ExecReply {
		h.client.Executable = filepath.Join(h.dir, "build")
		h.write(h.client.Executable, content, 0o755)
		encoded, _ := json.Marshal(input)
		return h.send(seal(t, controllerKey, agentv1.KindCommand, command(agentv1.TaskExecutorUpgrade, string(encoded))), agentv1.TaskExecutorUpgrade)
	}
	expect := func(path, want string) {
		t.Helper()
		content, err := os.ReadFile(path)
		if want == "" && errors.Is(err, os.ErrNotExist) {
			return
		}
		if err != nil || string(content) != want {
			t.Fatalf("%s holds %d bytes, %v", filepath.Base(path), len(content), err)
		}
	}

	h := newHost(t)
	for name, content := range map[string]string{"other content": strings.Replace(build, "new", "bad", 1), "short": build[:100]} {
		reply := send(h, good, content)
		if reply.Refusal == nil || reply.Refusal.Code != agentv1.RefusalInvalidRequest {
			t.Fatalf("%s: %+v", name, reply)
		}
		expect(h.service.binary, "old build")
		expect(h.service.binary+".previous", "")
	}

	reply := send(h, good, build)
	var output agentv1.ExecutorUpgrade
	if reply.Refusal != nil || json.Unmarshal(reply.Output, &output) != nil || output.SHA256 != good.SHA256 || output.Unchanged {
		t.Fatalf("upgrade: %+v %+v", reply, reply.Refusal)
	}
	expect(h.service.binary, build)
	expect(h.service.binary+".previous", "old build")
	if info, err := os.Stat(h.service.binary); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v, %v", info.Mode(), err)
	}

	// Again: nothing changes, and the previous build is not lost.
	reply = send(h, good, build)
	if json.Unmarshal(reply.Output, &output) != nil || !output.Unchanged {
		t.Fatalf("second upgrade: %+v", reply)
	}
	expect(h.service.binary+".previous", "old build")
	if leftovers, _ := filepath.Glob(filepath.Join(h.dir, ".executor*")); len(leftovers) != 0 {
		t.Fatalf("temporary files left: %v", leftovers)
	}

	denied := newHost(t)
	denied.config("allow", "executor.probe\n")
	if reply := send(denied, good, build); reply.Refusal == nil || reply.Refusal.Code != agentv1.CodeTaskNotAllowed {
		t.Fatalf("not allowed: %+v", reply)
	}
	expect(denied.service.binary, "old build")
}

func TestForwardErrors(t *testing.T) {
	envelope := seal(t, controllerKey, agentv1.KindCommand, command(agentv1.TaskExecutorProbe, `{}`))
	h := newHost(t)
	missing := forward.Client{Path: filepath.Join(h.dir, "none")}
	if _, err := missing.Forward(context.Background(), envelope, agentv1.TaskExecutorProbe, nil); !errors.Is(err, forward.ErrMissing) {
		t.Fatalf("no socket: %v", err)
	}
	if os.Getuid() != 0 {
		if err := os.Chmod(h.client.Path, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := h.client.Forward(context.Background(), envelope, agentv1.TaskExecutorProbe, nil); !errors.Is(err, forward.ErrDenied) {
			t.Fatalf("socket closed to this user: %v", err)
		}
	}
	silent, err := net.Listen("unix", filepath.Join(h.dir, "q"))
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	go func() {
		conn, err := silent.Accept()
		if err == nil {
			_ = conn.Close()
		}
	}()
	client := forward.Client{Path: filepath.Join(h.dir, "q")}
	if _, err := client.Forward(context.Background(), envelope, agentv1.TaskExecutorProbe, nil); !errors.Is(err, forward.ErrReplyLost) {
		t.Fatalf("closed without a reply: %v", err)
	}
}

func TestPeerNeedsTheGroup(t *testing.T) {
	for name, test := range map[string]struct {
		who  peer
		want bool
	}{
		"root":          {peer{}, true},
		"primary":       {peer{uid: 1000, gid: 42}, true},
		"supplementary": {peer{uid: 1000, gid: 1000, groups: []uint32{7, 42}}, true},
		"outside":       {peer{uid: 1000, gid: 1000, groups: []uint32{7}}, false},
	} {
		if got := test.who.allowed(42); got != test.want {
			t.Errorf("%s: allowed = %v", name, got)
		}
	}
}
