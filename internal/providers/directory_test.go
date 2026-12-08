package providers

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// directoryHost is a host with the directory type below its temporary tree.
func directoryHost(t *testing.T) *host {
	h := newHost(t)
	h.types[configv1.TypeDirectory] = DirectoryType(FileOptions{
		Base: h.dir, Owner: uint32(os.Getuid()), Refused: func(string) bool { return false },
	})
	return h
}

func (h *host) directory(name string, fields map[string]any) configv1.TaskItem {
	h.t.Helper()
	spec := map[string]any{"path": h.path(name), "owner": h.owner, "group": h.group}
	if fields["state"] == configv1.StateAbsent {
		spec = map[string]any{"path": h.path(name)}
	}
	for key, value := range fields {
		spec[key] = value
	}
	encoded, err := json.Marshal(spec)
	if err != nil {
		h.t.Fatal(err)
	}
	return configv1.TaskItem{ID: "d", Type: configv1.TypeDirectory, Spec: encoded}
}

func TestDirectoryCreateAdjustRemove(t *testing.T) {
	h := directoryHost(t)
	item := h.directory("app", map[string]any{"mode": "0750"})
	status(t, h.observe(item), configv1.StatusDrifted)
	if _, err := os.Lstat(h.path("app")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("observe created the directory")
	}
	status(t, h.apply(item), configv1.StatusChanged)
	status(t, h.apply(item), configv1.StatusUnchanged)
	if entries, err := os.ReadDir(h.dir); err != nil || len(entries) != 1 {
		t.Fatalf("temporary directories left: %v, %v", entries, err)
	}

	h.write("app/kept", "x", 0o600)
	before := h.mode("app", 0o750)
	item = h.directory("app", nil) // the default mode
	if got := h.observe(item); len(got.Changes) != 1 || got.Changes[0] != (configv1.Change{Property: "mode", From: "0750", To: "0755"}) {
		t.Fatalf("changes = %+v", got.Changes)
	}
	status(t, h.apply(item), configv1.StatusChanged)
	if after := h.mode("app", 0o755); !os.SameFile(before, after) || h.content("app/kept") != "x" {
		t.Fatal("the directory was replaced or its content changed")
	}

	absent := h.directory("app", map[string]any{"state": "absent"})
	full := h.apply(absent)
	class(t, full, configv1.ClassPreconditionFailed)
	if h.content("app/kept") != "x" {
		t.Fatal("content was removed")
	}
	if err := os.Remove(h.path("app/kept")); err != nil {
		t.Fatal(err)
	}
	status(t, h.apply(absent), configv1.StatusChanged)
	status(t, h.apply(absent), configv1.StatusUnchanged)
}

func (h *host) mode(name string, want os.FileMode) os.FileInfo {
	h.t.Helper()
	info, err := os.Lstat(h.path(name))
	if err != nil || !info.IsDir() || info.Mode().Perm() != want {
		h.t.Fatalf("%s: %v %v, want a directory with %o", name, info, err, want)
	}
	return info
}

func TestDirectoryStalePlanChangesNothing(t *testing.T) {
	h := directoryHost(t)
	status(t, h.apply(h.directory("d", map[string]any{"mode": "0700"})), configv1.StatusChanged)
	item := h.directory("d", map[string]any{"mode": "0755"})
	item.Fingerprint = h.observe(item).Fingerprint
	if err := os.Chmod(h.path("d"), 0o750); err != nil {
		t.Fatal(err)
	}
	class(t, h.run(context.Background(), true, item), configv1.ClassStalePlan)
	h.mode("d", 0o750)
}

func TestDirectoryPreconditions(t *testing.T) {
	h := directoryHost(t)
	h.write("file", "x", 0o600)
	status(t, h.apply(h.directory("real", nil)), configv1.StatusChanged)
	if err := os.Symlink(h.path("real"), h.path("link")); err != nil {
		t.Fatal(err)
	}
	status(t, h.apply(h.directory("open", nil)), configv1.StatusChanged)
	if err := os.Chmod(h.path("open"), 0o777); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"file", "link", "link/below", "missing/below", "open/below"} {
		class(t, h.observe(h.directory(name, nil)), configv1.ClassPreconditionFailed)
	}
	for _, name := range []string{"file", "link"} {
		class(t, h.observe(h.directory(name, map[string]any{"state": "absent"})), configv1.ClassPreconditionFailed)
	}
	status(t, h.observe(h.directory("missing/below", map[string]any{"state": "absent"})), configv1.StatusCompliant)
	class(t, h.observe(h.directory("d", map[string]any{"owner": "no-such-user"})), configv1.ClassPreconditionFailed)
}

func TestRefusedDirectory(t *testing.T) {
	for _, path := range []string{
		"/", "/bin", "/boot", "/etc", "/usr", "/usr/local", "/var", "/var/lib", "/var/log", "/run",
		"/etc/machinarchy", "/etc/machinarchy/executor", "/home", "/home/a", "/tmp",
		"/var/lib/private", "/usr/local/lib", "/usr/local/libexec", "/etc/polkit-1", "/etc/polkit-1/rules.d",
		"/etc/systemd", "/etc/systemd/system", "/usr/lib/systemd/system", "/etc/systemd/system/multi-user.target.wants",
		"/etc/systemd/user", "/srv/user/.local", "/srv/user/.local/state", "/srv/user/.local/state/machinarchy/x",
	} {
		if !RefusedDirectory(path) {
			t.Errorf("%s allowed", path)
		}
	}
	for _, path := range []string{
		"/srv", "/srv/app", "/opt/app", "/etc/myapp", "/var/lib/myapp", "/var/log/myapp", "/usr/local/share/app",
		"/etc/systemd/system/nginx.service.d",
	} {
		if RefusedDirectory(path) {
			t.Errorf("%s refused", path)
		}
	}
	class(t, newHostWith(t, DirectoryType(FileOptions{})).observe(configv1.TaskItem{
		ID: "etc", Type: configv1.TypeDirectory, Spec: json.RawMessage(`{"path":"/etc"}`),
	}), configv1.ClassNotAllowed)
}

func newHostWith(t *testing.T, directories Type) *host {
	h := newHost(t)
	h.types[configv1.TypeDirectory] = directories
	return h
}

// D1: mode cannot express the special bits, so applying removes them.
func TestDirectorySpecialBitsAreADifference(t *testing.T) {
	h := directoryHost(t)
	item := h.directory("d", nil)
	status(t, h.apply(item), configv1.StatusChanged)
	if err := os.Chmod(h.path("d"), os.ModeSticky|0o755); err != nil {
		t.Fatal(err)
	}
	if got := h.observe(item); len(got.Changes) != 1 || got.Changes[0].From != "1755" {
		t.Fatalf("changes = %+v", got.Changes)
	}
	status(t, h.apply(item), configv1.StatusChanged)
	if info := h.mode("d", 0o755); info.Mode()&os.ModeSticky != 0 {
		t.Fatalf("mode = %v", info.Mode())
	}
}
