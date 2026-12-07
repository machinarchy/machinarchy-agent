package ephemeral

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/forward"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// fakeService answers each connection with reply, or hangs up without one, and
// reports what it received.
func fakeService(t *testing.T, reply *agentv1.ExecReply) (forward.Client, chan []byte) {
	t.Helper()
	dir, err := os.MkdirTemp("", "mx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	listener, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	received := make(chan []byte, 8)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			data := make([]byte, agentv1.MaxCommandMessageBytes)
			n, _ := conn.Read(data)
			received <- data[:n]
			if reply != nil {
				framed, _ := agentv1.EncodeExecReply(reply)
				_, _ = conn.Write(framed)
			}
			_ = conn.Close()
		}
	}()
	return forward.Client{Path: filepath.Join(dir, "s")}, received
}

func TestPrivilegedRequestIsForwardedAndNeverRunsHere(t *testing.T) {
	home := setHome(t)
	marker := filepath.Join(home, "marker")
	request := execRequest("touch", marker)
	request.Privileged = true
	input := seal(t, request)
	code := 0
	client, received := fakeService(t, &agentv1.ExecReply{ProtocolVersion: 1, ExecutorVersion: "v-root",
		CommandID: request.CommandID, State: agentv1.ExecStateExited, ExitCode: &code})

	reply := send(t, input, func(e *executor) { e.privileged = client })
	if reply.ExecutorVersion != "v-root" || reply.State != agentv1.ExecStateExited {
		t.Fatalf("reply = %+v", reply)
	}
	_, envelope, err := agentv1.SplitExecInput(input)
	if err != nil {
		t.Fatal(err)
	}
	// The envelope arrives unchanged, without the key line.
	if got := <-received; string(got) != string(envelope) {
		t.Fatalf("forwarded %q, want %q", got, envelope)
	}
	for _, path := range []string{marker, filepath.Join(home, ".local")} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s exists: the request was acted on here", path)
		}
	}
}

func TestPrivilegedRequestWithoutTheServiceIsRefused(t *testing.T) {
	home := setHome(t)
	marker := filepath.Join(home, "marker")
	request := execRequest("touch", marker)
	request.Privileged = true
	reply := send(t, seal(t, request), func(e *executor) { e.privileged = forward.Client{Path: filepath.Join(home, "none")} })
	wantRefusal(t, "no service", reply, agentv1.CodePrivilegedExecutorMissing)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a privileged task ran unprivileged")
	}
}

func TestPrivilegedRequestWithoutAReplyHasNone(t *testing.T) {
	setHome(t)
	client, _ := fakeService(t, nil)
	request := execRequest("true")
	request.Privileged = true
	out := &syncBuffer{}
	e := testExecutor(seal(t, request), out)
	e.privileged = client
	if code := e.run(); code != ExitNoReply {
		t.Fatalf("run() = %d", code)
	}
	if _, err := agentv1.ParseExecReply(out.Bytes()); err == nil {
		t.Fatalf("a reply was written: %q", out.String())
	}
}

func TestUnprivilegedRequestNeverReachesTheService(t *testing.T) {
	setHome(t)
	client, received := fakeService(t, nil)
	configure := func(e *executor) { e.privileged = client }
	if reply := send(t, seal(t, execRequest("true")), configure); reply.State != agentv1.ExecStateExited {
		t.Fatalf("reply = %+v", reply)
	}
	for _, task := range []string{agentv1.TaskExecutorProbe, agentv1.TaskExecutorUpgrade} {
		request := execRequest("true")
		request.Launch.Task, request.Launch.Input = task, []byte(`{}`)
		wantRefusal(t, task, send(t, seal(t, request), configure), agentv1.RefusalUnknownTask)
	}
	if len(received) != 0 {
		t.Fatal("an unprivileged request reached the root executor")
	}
}

// An entry is never visible without its expiry, and nothing else is left.
func TestLedgerEntryCarriesItsExpiry(t *testing.T) {
	ledger, err := OpenLedger(setHome(t))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	expires := now.Add(time.Minute).Truncate(time.Second)
	if err := ledger.Record("cmd-expiry", expires, now); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(ledger.dir.ledgerDir(), "cmd-expiry"))
	if err != nil || !info.ModTime().Equal(expires) || info.Mode().Perm() != 0o600 {
		t.Fatalf("entry = %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(ledger.dir.path, "ledger.new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged file left: %v", err)
	}
	if err := ledger.Record("cmd-expiry", expires, now); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("replay = %v", err)
	}
}
