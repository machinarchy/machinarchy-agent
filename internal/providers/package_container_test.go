//go:build linux

package providers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// Test packages, the same on every distribution: mnh-app needs mnh-lib,
// mnh-rival conflicts with mnh-app and mnh-new needs mnh-lib 2. The rpm ones
// are built by scripts/build-rpm-fixtures.sh, the deb ones here.

const (
	appMarker   = "/var/lib/mnh-app.installed"
	rpmRepoPath = "MACHINARCHY_AGENT_RPM_REPO"
)

func command(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// packageRepository points the container at a local repository of the test
// packages only, and returns the manager and the file of a version of mnh-lib.
func packageRepository(t *testing.T) (manager string, library func(version string) string) {
	t.Helper()
	manager, err := hostManager()
	if err != nil {
		t.Fatal(err)
	}
	if manager == managerDnf {
		repo := os.Getenv(rpmRepoPath)
		if repo == "" {
			t.Fatalf("%s is not set", rpmRepoPath)
		}
		old, err := filepath.Glob("/etc/yum.repos.d/*.repo")
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range old {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}
		write(t, "/etc/yum.repos.d/mnh.repo", "[mnh]\nname=mnh\nbaseurl=file://"+repo+"\ngpgcheck=0\n", 0o644)
		return manager, func(version string) string {
			return filepath.Join(repo, "noarch", "mnh-lib-"+version+"-1.noarch.rpm")
		}
	}
	const repo = "/var/tmp/mnh-repo"
	library = func(version string) string { return filepath.Join(repo, "mnh-lib_"+version+".deb") }
	if _, err := os.Stat(filepath.Join(repo, "Packages")); err == nil {
		return manager, library
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	var index bytes.Buffer
	for _, p := range []struct{ name, version, relation, postinst string }{
		{name: "mnh-lib", version: "1"},
		{name: "mnh-lib", version: "2"},
		{name: "mnh-app", version: "1", relation: "Depends: mnh-lib\n", postinst: "#!/bin/sh\n: >" + appMarker + "\n"},
		{name: "mnh-rival", version: "1", relation: "Conflicts: mnh-app\n"},
		{name: "mnh-new", version: "1", relation: "Depends: mnh-lib (>= 2)\n"},
	} {
		root := t.TempDir()
		if err := os.Chmod(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(root, "DEBIAN"), 0o755); err != nil {
			t.Fatal(err)
		}
		control := fmt.Sprintf("Package: %s\nVersion: %s\nArchitecture: all\nMaintainer: test <test@example.com>\n%sDescription: test\n",
			p.name, p.version, p.relation)
		write(t, filepath.Join(root, "DEBIAN", "control"), control, 0o644)
		if p.postinst != "" {
			write(t, filepath.Join(root, "DEBIAN", "postinst"), p.postinst, 0o755)
		}
		file := p.name + "_" + p.version + ".deb"
		command(t, "/usr/bin/dpkg-deb", "-b", root, filepath.Join(repo, file))
		built, err := os.Open(filepath.Join(repo, file))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.New()
		size, err := io.Copy(sum, built)
		_ = built.Close()
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&index, "%sFilename: ./%s\nSize: %d\nSHA256: %x\n\n", control, file, size, sum.Sum(nil))
	}
	write(t, filepath.Join(repo, "Packages"), index.String(), 0o644)
	if err := os.RemoveAll("/etc/apt/sources.list.d"); err != nil {
		t.Fatal(err)
	}
	write(t, "/etc/apt/sources.list", "deb [trusted=yes] file:"+repo+" ./\n", 0o644)
	command(t, aptGet, "update")
	return manager, library
}

// The package provider as root against the distribution's own tools: what it
// refuses, what it leaves alone and how it waits for a lock.
func TestPackageProviderAsRoot(t *testing.T) {
	if os.Getenv("MACHINARCHY_AGENT_CONTAINER_TEST") != "1" {
		t.Skip("set by make distro-test")
	}
	manager, library := packageRepository(t)
	tool, essential, lock := dpkgInstallTool, "base-files", "/var/lib/dpkg/lock-frontend"
	if manager == managerDnf {
		tool, essential, lock = rpmInstallTool, "setup", "/var/lib/rpm/.rpm.lock"
	}
	run := func(ctx context.Context, apply bool, name, state, fingerprint string) configv1.ItemResult {
		spec, err := json.Marshal(map[string]string{"name": name, "state": state})
		if err != nil {
			t.Fatal(err)
		}
		return Run(ctx, NewTypes(), Request{
			Apply: apply, Allowed: func(string, string) bool { return true },
			Input: configv1.TaskInput{FingerprintKey: bytes.Repeat([]byte{1}, 32), Items: []configv1.TaskItem{
				{ID: "a", Type: configv1.TypePackage, Spec: spec, Fingerprint: fingerprint},
			}},
		}).Items[0]
	}
	apply := func(name, state string) configv1.ItemResult {
		plan := run(context.Background(), false, name, state, "")
		return run(context.Background(), true, name, state, plan.Fingerprint)
	}
	status := func(name, state string, want configv1.Status) {
		t.Helper()
		if got := apply(name, state); got.Status != want {
			t.Fatalf("%s %s = %+v %+v, want %s", name, state, got, got.Error, want)
		}
	}
	refused := func(name, state string, class configv1.ErrorClass) {
		t.Helper()
		got := apply(name, state)
		if got.Status != configv1.StatusFailed || got.Error == nil || got.Error.Class != class || got.HostMayHaveChanged {
			t.Fatalf("%s %s = %+v %+v, want %s", name, state, got, got.Error, class)
		}
	}
	installed := func(name string, want bool) {
		t.Helper()
		got := run(context.Background(), false, name, "present", "")
		if (got.Status == configv1.StatusCompliant) != want {
			t.Fatalf("%s installed: %+v %+v, want %v", name, got, got.Error, want)
		}
	}

	// A clean start, whatever ran before.
	for _, name := range []string{"mnh-app", "mnh-lib"} {
		if got := apply(name, "absent"); got.Error != nil {
			t.Fatalf("%s absent = %+v %+v", name, got, got.Error)
		}
	}
	_ = os.Remove(appMarker)

	// Under the service's mask, a package's files stay readable.
	previous := syscall.Umask(0o077)
	status("mnh-app", "present", configv1.StatusChanged)
	syscall.Umask(previous)
	if info, err := os.Stat(appMarker); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("the maintainer script's file: %v %v", info, err)
	}
	installed("mnh-lib", true)

	refused("mnh-lib", "absent", configv1.ClassPreconditionFailed) // mnh-app needs it
	installed("mnh-app", true)
	refused("mnh-rival", "present", configv1.ClassPreconditionFailed) // would remove mnh-app
	installed("mnh-app", true)
	status("mnh-app", "absent", configv1.StatusChanged)
	installed("mnh-lib", true) // an unused dependency stays

	command(t, tool[0], append(tool[1:], library("1"))...)
	refused("mnh-new", "present", configv1.ClassPreconditionFailed) // would upgrade mnh-lib
	installed("mnh-new", false)

	refused("mnh.app", "present", configv1.ClassPreconditionFailed) // not a pattern
	refused("mnh-nothing", "present", configv1.ClassPreconditionFailed)
	refused(essential, "absent", configv1.ClassNotAllowed)

	// Another process holds the lock until the deadline.
	plan := run(context.Background(), false, "mnh-app", "present", "")
	held, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o640)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.FcntlFlock(held.Fd(), syscall.F_SETLK, &syscall.Flock_t{Type: syscall.F_WRLCK}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := run(ctx, true, "mnh-app", "present", plan.Fingerprint)
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if got.Error == nil || got.Error.Class != configv1.ClassTimedOut || got.HostMayHaveChanged {
		t.Fatalf("held lock = %+v %+v", got, got.Error)
	}
	installed("mnh-app", false)
}

var (
	dpkgInstallTool = []string{"/usr/bin/dpkg", "--force-downgrade", "-i"}
	rpmInstallTool  = []string{rpm, "-U", "--oldpackage"}
)
