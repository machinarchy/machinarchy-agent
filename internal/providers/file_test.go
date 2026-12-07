package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// host is a temporary tree owned by the test user.
type host struct {
	t       *testing.T
	dir     string
	types   Types
	owner   string
	group   string
	allowed func(string, string) bool
}

func newHost(t *testing.T) *host {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	group, err := user.LookupGroupId(account.Gid)
	if err != nil {
		t.Fatal(err)
	}
	return &host{
		t: t, dir: dir, owner: account.Username, group: group.Name,
		types: Types{configv1.TypeFile: FileType(FileOptions{
			Base: dir, Owner: uint32(os.Getuid()), Refused: func(string) bool { return false },
		})},
		allowed: func(string, string) bool { return true },
	}
}

func (h *host) path(name string) string { return filepath.Join(h.dir, name) }

// item is a present file owned by the test user; fields override.
func (h *host) item(name, content string, fields map[string]any) configv1.TaskItem {
	h.t.Helper()
	spec := map[string]any{"path": h.path(name), "content": content, "owner": h.owner, "group": h.group, "mode": "0640"}
	for key, value := range fields {
		if value == nil {
			delete(spec, key)
		} else {
			spec[key] = value
		}
	}
	encoded, err := json.Marshal(spec)
	if err != nil {
		h.t.Fatal(err)
	}
	return configv1.TaskItem{ID: "item", Type: configv1.TypeFile, Spec: encoded}
}

func (h *host) absent(name string) configv1.TaskItem {
	return h.item(name, "", map[string]any{"state": "absent", "content": nil, "owner": nil, "group": nil, "mode": nil})
}

func (h *host) run(ctx context.Context, apply bool, item configv1.TaskItem) configv1.ItemResult {
	h.t.Helper()
	input := configv1.TaskInput{FingerprintKey: bytes.Repeat([]byte{7}, 32), Items: []configv1.TaskItem{item}}
	output := Run(ctx, h.types, Request{Apply: apply, Input: input, Allowed: h.allowed})
	if len(output.Items) != 1 {
		h.t.Fatalf("results = %+v", output)
	}
	return output.Items[0]
}

func (h *host) observe(item configv1.TaskItem) configv1.ItemResult {
	return h.run(context.Background(), false, item)
}

// apply plans, then applies with the planned fingerprint.
func (h *host) apply(item configv1.TaskItem) configv1.ItemResult {
	item.Fingerprint = h.observe(item).Fingerprint
	return h.run(context.Background(), true, item)
}

func (h *host) write(name, content string, mode os.FileMode) {
	h.t.Helper()
	if err := os.WriteFile(h.path(name), []byte(content), mode); err != nil {
		h.t.Fatal(err)
	}
	if err := errors.Join(os.Chmod(h.path(name), mode), os.Chown(h.path(name), os.Getuid(), os.Getgid())); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) content(name string) string {
	h.t.Helper()
	data, err := os.ReadFile(h.path(name))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(data)
}

func status(t *testing.T, result configv1.ItemResult, want configv1.Status) {
	t.Helper()
	if result.Status != want || result.Error != nil {
		t.Fatalf("status = %s, error = %+v, want %s", result.Status, result.Error, want)
	}
}

func class(t *testing.T, result configv1.ItemResult, want configv1.ErrorClass) {
	t.Helper()
	if result.Status != configv1.StatusFailed || result.Error == nil || result.Error.Class != want || result.HostMayHaveChanged {
		t.Fatalf("result = %+v %+v, want %s", result, result.Error, want)
	}
}

func TestApplyThenApplyReportsUnchanged(t *testing.T) {
	h := newHost(t)
	item := h.item("motd", "hello\n", nil)
	plan := h.observe(item)
	status(t, plan, configv1.StatusDrifted)
	if _, err := os.Lstat(h.path("motd")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("observe created the file")
	}
	item.Fingerprint = plan.Fingerprint
	first := h.run(context.Background(), true, item)
	status(t, first, configv1.StatusChanged)
	if !first.HostMayHaveChanged || h.content("motd") != "hello\n" {
		t.Fatalf("first apply = %+v", first)
	}
	info, err := os.Stat(h.path("motd"))
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v, %v", info.Mode(), err)
	}
	// The same plan again, then a new plan.
	second := h.run(context.Background(), true, item)
	status(t, second, configv1.StatusUnchanged)
	status(t, h.apply(item), configv1.StatusUnchanged)
	status(t, h.observe(item), configv1.StatusCompliant)
	after, err := os.Stat(h.path("motd"))
	if err != nil || second.HostMayHaveChanged || !os.SameFile(info, after) {
		t.Fatal("a second apply wrote the file")
	}
	if entries, err := os.ReadDir(h.dir); err != nil || len(entries) != 1 {
		t.Fatalf("temporary files left: %v, %v", entries, err)
	}
}

func TestDriftNamesPropertiesButNeverContent(t *testing.T) {
	h := newHost(t)
	h.write("app.conf", "top-secret-old\n", 0o600)
	result := h.observe(h.item("app.conf", "top-secret-new\n", nil))
	status(t, result, configv1.StatusDrifted)
	want := []configv1.Change{{Property: "content"}, {Property: "mode", From: "0600", To: "0640"}}
	if len(result.Changes) != 2 || result.Changes[0] != want[0] || result.Changes[1] != want[1] {
		t.Fatalf("changes = %+v", result.Changes)
	}
	encoded, err := json.Marshal(result)
	if err != nil || strings.Contains(string(encoded), "top-secret") {
		t.Fatalf("content left the host: %s", encoded)
	}
	if h.content("app.conf") != "top-secret-old\n" {
		t.Fatal("observe changed the file")
	}
}

func TestStalePlanChangesNothing(t *testing.T) {
	h := newHost(t)
	h.write("f", "one", 0o640)
	item := h.item("f", "two", nil)
	item.Fingerprint = h.observe(item).Fingerprint
	h.write("f", "edited by hand", 0o640)
	class(t, h.run(context.Background(), true, item), configv1.ClassStalePlan)
	if h.content("f") != "edited by hand" {
		t.Fatal("a stale plan was applied")
	}
}

func TestReplacingKeepsOtherHardLinks(t *testing.T) {
	h := newHost(t)
	h.write("f", "old", 0o600)
	if err := os.Link(h.path("f"), h.path("link")); err != nil {
		t.Fatal(err)
	}
	status(t, h.apply(h.item("f", "new", nil)), configv1.StatusChanged)
	info, err := os.Stat(h.path("link"))
	if err != nil || info.Mode().Perm() != 0o600 || h.content("link") != "old" {
		t.Fatal("the other link was changed")
	}
}

func TestAbsent(t *testing.T) {
	h := newHost(t)
	h.write("f", "x", 0o644)
	result := h.apply(h.absent("f"))
	status(t, result, configv1.StatusChanged)
	if _, err := os.Lstat(h.path("f")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the file is still there")
	}
	status(t, h.apply(h.absent("f")), configv1.StatusUnchanged)
	status(t, h.observe(h.absent("missing/dir/f")), configv1.StatusCompliant)
}

func TestPreconditions(t *testing.T) {
	h := newHost(t)
	h.write("plain", "keep", 0o644)
	if err := errors.Join(
		os.Mkdir(h.path("dir"), 0o755), os.Mkdir(h.path("open"), 0o755), os.Chmod(h.path("open"), 0o777),
		os.Symlink(h.path("plain"), h.path("link")), os.Symlink(h.path("dir"), h.path("dirlink")),
		syscall.Mkfifo(h.path("fifo"), 0o644),
	); err != nil {
		t.Fatal(err)
	}
	for name, item := range map[string]configv1.TaskItem{
		"directory":          h.item("dir", "x", nil),
		"link":               h.item("link", "x", nil),
		"absent link":        h.absent("link"),
		"absent directory":   h.absent("dir"),
		"fifo":               h.item("fifo", "x", nil),
		"parent is a link":   h.item("dirlink/f", "x", nil),
		"parent is a file":   h.item("plain/f", "x", nil),
		"parent is missing":  h.item("none/f", "x", nil),
		"parent is writable": h.item("open/f", "x", nil),
		"unknown user":       h.item("f", "x", map[string]any{"owner": "no-such-user-x"}),
		"unknown group":      h.item("f", "x", map[string]any{"group": "no-such-group-x"}),
	} {
		t.Run(name, func(t *testing.T) {
			class(t, h.observe(item), configv1.ClassPreconditionFailed)
			item.Fingerprint = "sha256:" + strings.Repeat("0", 64)
			class(t, h.run(context.Background(), true, item), configv1.ClassPreconditionFailed)
		})
	}
	if h.content("plain") != "keep" {
		t.Fatal("a refused item changed a file")
	}
}

func TestRefusals(t *testing.T) {
	h := newHost(t)
	secret := h.item("f", "", map[string]any{"content": nil, "mode": "0600",
		"contentFrom": map[string]any{"secret": map[string]any{"id": "11111111-1111-1111-1111-111111111111", "version": 1}}})
	class(t, h.observe(secret), configv1.ClassSecretUnavailable)
	class(t, h.observe(h.item("f", "x", map[string]any{"mode": "4755"})), configv1.ClassInvalidSpec)
	class(t, h.observe(h.item("f", "x", map[string]any{"acl": "x"})), configv1.ClassUnsupportedItem)
	unknown := h.item("f", "x", nil)
	unknown.Type = "package"
	class(t, h.observe(unknown), configv1.ClassUnsupportedItem)
	h.allowed = func(string, string) bool { return false }
	class(t, h.observe(h.item("f", "x", nil)), configv1.ClassNotAllowed)
	h.allowed = nil
	class(t, h.observe(h.item("f", "x", nil)), configv1.ClassNotAllowed)
}

func TestExistingFileTooLarge(t *testing.T) {
	h := newHost(t)
	h.write("big", "", 0o644)
	if err := os.Truncate(h.path("big"), maxExistingBytes+1); err != nil {
		t.Fatal(err)
	}
	class(t, h.observe(h.item("big", "x", nil)), configv1.ClassPreconditionFailed)
}

func TestPermissionDenied(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root is not refused")
	}
	h := newHost(t)
	h.write("f", "x", 0o000)
	class(t, h.observe(h.item("f", "y", nil)), configv1.ClassPermissionDenied)
}

func TestCancelledAndTimedOutRunNothing(t *testing.T) {
	h := newHost(t)
	item := h.item("f", "x", nil)
	item.Fingerprint = h.observe(item).Fingerprint
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, done := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer done()
	for want, ctx := range map[configv1.ErrorClass]context.Context{configv1.ClassCancelled: cancelled, configv1.ClassTimedOut: expired} {
		result := h.run(ctx, true, item)
		if result.Status != configv1.StatusNotRun || result.Error.Class != want || result.HostMayHaveChanged {
			t.Fatalf("result = %+v", result)
		}
	}
	if _, err := os.Lstat(h.path("f")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a stopped task wrote")
	}
}

// fake drives the paths a real file cannot be made to take.
type fake struct {
	applyErr, observeAfter error
	changed, panics        bool
	applied                bool
}

type none struct{}

func (none) Properties() any                       { return "same" }
func (f *fake) Key() string                        { return "/k" }
func (f *fake) Diff(Observation) []configv1.Change { return []configv1.Change{{Property: "p"}} }
func (f *fake) Observe(context.Context) (Observation, error) {
	if f.applied {
		return none{}, f.observeAfter
	}
	return none{}, nil
}

func (f *fake) Apply(context.Context, Observation) (bool, error) {
	f.applied = true
	if f.panics {
		panic("boom with content")
	}
	return f.changed, f.applyErr
}

func TestOutcomesAfterAWrite(t *testing.T) {
	for name, test := range map[string]struct {
		resource *fake
		status   configv1.Status
		class    configv1.ErrorClass
		changed  bool
	}{
		"full disk":     {&fake{applyErr: syscall.ENOSPC}, configv1.StatusFailed, configv1.ClassInsufficientResources, false},
		"read only":     {&fake{applyErr: syscall.EROFS}, configv1.StatusFailed, configv1.ClassPermissionDenied, false},
		"after rename":  {&fake{applyErr: syscall.EIO, changed: true}, configv1.StatusFailed, configv1.ClassIOError, true},
		"unverifiable":  {&fake{changed: true, observeAfter: syscall.EIO}, configv1.StatusUnknown, configv1.ClassIOError, true},
		"still differs": {&fake{changed: true}, configv1.StatusFailed, configv1.ClassVerificationFailed, true},
		"panic":         {&fake{panics: true}, configv1.StatusUnknown, configv1.ClassInternal, true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			h.types = Types{"fake": func(json.RawMessage) (Resource, error) { return test.resource, nil }}
			item := configv1.TaskItem{ID: "a", Type: "fake"}
			item.Fingerprint = h.run(context.Background(), false, item).Fingerprint
			result := h.run(context.Background(), true, item)
			if result.Status != test.status || result.Error.Class != test.class || result.HostMayHaveChanged != test.changed ||
				strings.Contains(result.Error.Message, "content") {
				t.Fatalf("result = %+v %+v", result, result.Error)
			}
		})
	}
}

func TestRefusedPath(t *testing.T) {
	for _, path := range []string{
		"/etc/machinarchy/executor/allow", "/etc/machinarchy/executor/trusted-keys", "/etc/machinarchy-agent/agent.env",
		"/usr/local/libexec/machinarchy/executor", "/usr/local/bin/machinarchy-agent", "/usr/local/bin/machinarchy-agent.previous",
		"/var/lib/machinarchy-executor/exec/ledger/x", "/var/lib/machinarchy-agent/state.json", "/run/machinarchy/executor.sock",
		"/etc/systemd/system/machinarchy-executor@.service", "/etc/systemd/system/machinarchy-executor@.service.d/x.conf",
		"/usr/lib/systemd/system/machinarchy-agent.service", "/etc/systemd/system/sockets.target.wants/machinarchy-executor.socket",
		"/srv/deploy/.local/state/machinarchy/exec/ledger/x", "/home/a/.profile", "/root/.ssh/authorized_keys",
		"/usr/local/lib/machinarchy-agent/machinarchy-agent.previous",
		"/usr/local/lib/machinarchy-agent/machinarchy-agent.service.previous",
		"/etc/polkit-1/rules.d/50-machinarchy-agent.rules", "/etc/polkit-1/rules.d/.50-machinarchy-agent.abc123",
		"/tmp/x", "/var/tmp/x", "/proc/sys/kernel/x", "/sys/x", "/run/user/1000/x",
	} {
		if !RefusedPath(path) {
			t.Errorf("%s is allowed", path)
		}
	}
	for _, path := range []string{"/etc/motd", "/etc/myapp/machinarchy-notes", "/etc/machinarchy-app.conf",
		"/etc/systemd/system/myapp.service", "/etc/polkit-1/rules.d/60-myapp.rules", "/usr/local/lib/myapp/x", "/homes/x", "/tmpfiles", "/usr/local/bin/other"} {
		if RefusedPath(path) {
			t.Errorf("%s is refused", path)
		}
	}
	// A refused path is never read.
	if _, err := FileType(FileOptions{})(json.RawMessage(`{"path":"/root/x","content":""}`)); err == nil {
		t.Fatal("a refused path was accepted")
	}
}

func TestUnexpectedErrorsAreLoggedWithoutPaths(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(previous)
	got := describe(&os.PathError{Op: "open", Path: "/etc/private-name", Err: syscall.EIO})
	if got.Class != configv1.ClassIOError || !strings.Contains(logged.String(), "errno=") || strings.Contains(logged.String(), "private-name") {
		t.Fatalf("class %s, log %q", got.Class, logged.String())
	}
}
