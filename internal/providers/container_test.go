//go:build linux

package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// The provider with its production rules, as root, writing under /etc. It
// changes the host, so it runs only in a disposable container:
// make container-test.
func TestFileProviderAsRoot(t *testing.T) {
	if os.Getenv("MACHINARCHY_AGENT_CONTAINER_TEST") != "1" {
		t.Skip("set by make container-test")
	}
	if os.Geteuid() != 0 {
		t.Fatal("needs root")
	}
	dir, err := os.MkdirTemp("/etc", "provider-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	other, err := user.Lookup("nobody")
	if err != nil {
		t.Fatal(err)
	}
	group, err := user.LookupGroupId(other.Gid)
	if err != nil {
		t.Fatal(err)
	}
	run := func(apply bool, spec map[string]any, fingerprint string) configv1.ItemResult {
		encoded, err := json.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		return Run(context.Background(), NewTypes(), Request{
			Apply: apply, Allowed: func(string, string) bool { return true },
			Input: configv1.TaskInput{FingerprintKey: bytes.Repeat([]byte{1}, 32), Items: []configv1.TaskItem{
				{ID: "a", Type: configv1.TypeFile, Spec: encoded, Fingerprint: fingerprint},
			}},
		}).Items[0]
	}
	apply := func(spec map[string]any) configv1.ItemResult {
		return run(true, spec, run(false, spec, "").Fingerprint)
	}
	want := func(result configv1.ItemResult, status configv1.Status) {
		t.Helper()
		if result.Status != status {
			t.Fatalf("result = %+v %+v, want %s", result, result.Error, status)
		}
	}

	path := filepath.Join(dir, "app.conf")
	spec := map[string]any{"path": path, "content": "v1\n", "owner": other.Username, "group": group.Name, "mode": "0600"}
	want(apply(spec), configv1.StatusChanged)
	want(apply(spec), configv1.StatusUnchanged)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	stat := info.Sys().(*syscall.Stat_t)
	if info.Mode().Perm() != 0o600 || other.Uid != strconv.FormatUint(uint64(stat.Uid), 10) || other.Gid != strconv.FormatUint(uint64(stat.Gid), 10) {
		t.Fatalf("mode %v owner %d:%d", info.Mode(), stat.Uid, stat.Gid)
	}

	// Defaults: root:root 0644.
	spec = map[string]any{"path": path, "content": "v1\n"}
	if got := run(false, spec, ""); len(got.Changes) != 3 {
		t.Fatalf("changes = %+v", got.Changes)
	}
	want(apply(spec), configv1.StatusChanged)

	// A directory another user owns is refused, also for root.
	owned := filepath.Join(dir, "owned")
	if err := os.Mkdir(owned, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(owned, int(stat.Uid), int(stat.Gid)); err != nil {
		t.Fatal(err)
	}
	got := run(false, map[string]any{"path": filepath.Join(owned, "f"), "content": "x"}, "")
	if got.Error == nil || got.Error.Class != configv1.ClassPreconditionFailed {
		t.Fatalf("owned parent = %+v", got)
	}
	got = run(false, map[string]any{"path": "/etc/machinarchy/executor/allow", "content": "x"}, "")
	if got.Error == nil || got.Error.Class != configv1.ClassNotAllowed {
		t.Fatalf("allow list = %+v", got)
	}

	want(apply(map[string]any{"path": path, "state": "absent"}), configv1.StatusChanged)
	want(apply(map[string]any{"path": path, "state": "absent"}), configv1.StatusUnchanged)
}
