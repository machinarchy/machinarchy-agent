package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// fakeHost answers as the package tools of one host with one package.
type fakeHost struct {
	manager   string
	installed bool
	// candidate and simulation are the outputs of the read-only commands.
	candidate, simulation string
	flags                 string // dpkg's Essential and Protected columns
	// changes are the results of successive change commands.
	changes  []programResult
	onChange func(ctx context.Context)
	calls    []string
}

func (f *fakeHost) run(ctx context.Context, path string, args ...string) (programResult, error) {
	line := path + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	switch {
	case path == dpkgQuery:
		if !f.installed && f.flags == "" {
			return programResult{output: "dpkg-query: no packages found matching web\n", code: 1}, nil
		}
		status := "config-files"
		if f.installed {
			status = "installed"
		}
		flags := f.flags
		if flags == "" {
			flags = "no\tno"
		}
		return programResult{output: "web\t" + status + "\t" + flags + "\n"}, nil
	case path == rpm:
		if f.installed {
			return programResult{output: args[len(args)-1] + "\n"}, nil
		}
		return programResult{output: "package web is not installed\n", code: 1}, nil
	case path == aptCache, path == dnf && slices.Contains(args, "repoquery"):
		return programResult{output: f.candidate}, nil
	case path == aptGet && args[0] == "-s":
		return programResult{output: f.simulation}, nil
	case path == dnf && args[0] == "--assumeno":
		return programResult{output: f.simulation, code: 1}, nil
	}
	if f.onChange != nil {
		f.onChange(ctx)
	}
	result := programResult{}
	if len(f.changes) > 0 {
		result, f.changes = f.changes[0], f.changes[1:]
	}
	if result.code == 0 {
		f.installed = slices.Contains(args, "install")
	}
	return result, nil
}

func (f *fakeHost) changed() int {
	count := 0
	for _, call := range f.calls {
		if (strings.HasPrefix(call, aptGet) && !strings.HasPrefix(call, aptGet+" -s")) || strings.HasPrefix(call, dnf+" -y") {
			count++
		}
	}
	return count
}

func (f *fakeHost) item(ctx context.Context, t *testing.T, apply bool, spec, fingerprint string) configv1.ItemResult {
	t.Helper()
	types := Types{configv1.TypePackage: PackageType(PackageOptions{
		Manager: func() (string, error) { return f.manager, nil }, Run: f.run,
		Protected: func() []string { return []string{"setup"} }, LockRetry: time.Millisecond,
	})}
	return Run(ctx, types, Request{
		Apply: apply, Allowed: func(string, string) bool { return true },
		Input: configv1.TaskInput{FingerprintKey: bytes.Repeat([]byte{1}, 32), Items: []configv1.TaskItem{
			{ID: "a", Type: configv1.TypePackage, Spec: json.RawMessage(spec), Fingerprint: fingerprint},
		}},
	}).Items[0]
}

const (
	present = `{"name":"web"}`
	absent  = `{"name":"web","state":"absent"}`

	aptCandidate = "web:\n  Installed: (none)\n  Candidate: 1.0\n"
	aptInstall   = "Inst lib (2 repo [all])\nInst web (1.0 repo [all])\nConf web (1.0 repo [all])\n"
	aptRemove    = "Remv web [1.0]\n"
)

func dnfSummary(lines ...string) string {
	return "Dependencies resolved.\n\nTransaction Summary\n=====\n" + strings.Join(lines, "\n") + "\n\nOperation aborted.\n"
}

func apply(t *testing.T, f *fakeHost, spec string) configv1.ItemResult {
	t.Helper()
	plan := f.item(context.Background(), t, false, spec, "")
	return f.item(context.Background(), t, true, spec, plan.Fingerprint)
}

func TestPackageApplies(t *testing.T) {
	for name, tc := range map[string]struct {
		host *fakeHost
		spec string
		verb string
	}{
		"apt install": {&fakeHost{manager: managerApt, candidate: aptCandidate, simulation: aptInstall}, present, "install -- web"},
		"apt remove":  {&fakeHost{manager: managerApt, installed: true, simulation: aptRemove}, absent, "remove -- web"},
		"dnf install": {&fakeHost{manager: managerDnf, candidate: "web\n", simulation: dnfSummary("Install  2 Packages")}, present, "install -- web"},
		"dnf remove":  {&fakeHost{manager: managerDnf, installed: true, simulation: dnfSummary("Remove  1 Package")}, absent, "remove -- web"},
	} {
		t.Run(name, func(t *testing.T) {
			plan := tc.host.item(context.Background(), t, false, tc.spec, "")
			if plan.Status != configv1.StatusDrifted || len(plan.Changes) != 1 || plan.Changes[0].Property != "state" || tc.host.changed() != 0 {
				t.Fatalf("plan = %+v %+v", plan, plan.Error)
			}
			result := tc.host.item(context.Background(), t, true, tc.spec, plan.Fingerprint)
			if result.Status != configv1.StatusChanged || tc.host.changed() != 1 {
				t.Fatalf("apply = %+v %+v", result, result.Error)
			}
			if !slices.ContainsFunc(tc.host.calls, func(call string) bool { return strings.HasSuffix(call, tc.verb) }) {
				t.Fatalf("calls = %q", tc.host.calls)
			}
			again := tc.host.item(context.Background(), t, true, tc.spec, plan.Fingerprint)
			if again.Status != configv1.StatusUnchanged || tc.host.changed() != 1 {
				t.Fatalf("again = %+v", again)
			}
		})
	}
}

func TestPackageRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		host  *fakeHost
		spec  string
		class configv1.ErrorClass
	}{
		"pattern match only": {&fakeHost{manager: managerApt, candidate: "web-server:\n  Candidate: 1\n"}, present, configv1.ClassPreconditionFailed},
		"virtual package":    {&fakeHost{manager: managerApt, candidate: "web:\n  Candidate: (none)\n"}, present, configv1.ClassPreconditionFailed},
		"no metadata":        {&fakeHost{manager: managerDnf}, present, configv1.ClassPreconditionFailed},
		"apt upgrades another": {&fakeHost{manager: managerApt, candidate: aptCandidate,
			simulation: "Inst lib [1] (2 repo [all])\nInst web (1.0 repo [all])\n"}, present, configv1.ClassPreconditionFailed},
		"apt install removes": {&fakeHost{manager: managerApt, candidate: aptCandidate,
			simulation: "Remv old [1]\nInst web (1.0 repo [all])\n"}, present, configv1.ClassPreconditionFailed},
		"apt removes a dependant":     {&fakeHost{manager: managerApt, installed: true, simulation: "Remv app [1]\nRemv web [1]\n"}, absent, configv1.ClassPreconditionFailed},
		"apt simulation says nothing": {&fakeHost{manager: managerApt, candidate: aptCandidate}, present, configv1.ClassPreconditionFailed},
		"dnf upgrades": {&fakeHost{manager: managerDnf, candidate: "web\n",
			simulation: dnfSummary("Install  1 Package", "Upgrade  1 Package")}, present, configv1.ClassPreconditionFailed},
		"dnf removes two": {&fakeHost{manager: managerDnf, installed: true, simulation: dnfSummary("Remove  2 Packages")}, absent, configv1.ClassPreconditionFailed},
		"dnf unresolved":  {&fakeHost{manager: managerDnf, candidate: "web\n", simulation: "Error: conflicting requests\n"}, present, configv1.ClassPreconditionFailed},
		"essential":       {&fakeHost{manager: managerApt, installed: true, flags: "yes\tno", simulation: aptRemove}, absent, configv1.ClassNotAllowed},
		"protected":       {&fakeHost{manager: managerApt, installed: true, flags: "no\tyes", simulation: aptRemove}, absent, configv1.ClassNotAllowed},
		"dnf protected":   {&fakeHost{manager: managerDnf, installed: true}, `{"name":"setup","state":"absent"}`, configv1.ClassNotAllowed},
		"never removed":   {&fakeHost{manager: managerApt}, `{"name":"openssh-server","state":"absent"}`, configv1.ClassNotAllowed},
		"option as name":  {&fakeHost{manager: managerApt}, `{"name":"--purge"}`, configv1.ClassInvalidSpec},
	} {
		t.Run(name, func(t *testing.T) {
			result := tc.host.item(context.Background(), t, true, tc.spec, "")
			if result.Status != configv1.StatusFailed || result.Error == nil || result.Error.Class != tc.class ||
				result.HostMayHaveChanged || tc.host.changed() != 0 {
				t.Fatalf("result = %+v %+v, calls %q", result, result.Error, tc.host.calls)
			}
		})
	}
}

func TestPackageHeldLock(t *testing.T) {
	locked := programResult{code: 100, output: "E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 1 (apt)\n"}
	host := &fakeHost{manager: managerApt, candidate: aptCandidate, simulation: aptInstall, changes: []programResult{locked, locked}}
	if result := apply(t, host, present); result.Status != configv1.StatusChanged || host.changed() != 3 {
		t.Fatalf("result = %+v %+v after %d tries", result, result.Error, host.changed())
	}

	// Held until the deadline: nothing changed.
	host = &fakeHost{manager: managerApt, candidate: aptCandidate, simulation: aptInstall}
	plan := host.item(context.Background(), t, false, present, "")
	for range 1000 {
		host.changes = append(host.changes, locked)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	result := host.item(ctx, t, true, present, plan.Fingerprint)
	if result.Error == nil || result.Error.Class != configv1.ClassTimedOut || result.HostMayHaveChanged {
		t.Fatalf("result = %+v %+v", result, result.Error)
	}
}

func TestPackageCancellation(t *testing.T) {
	// Cancelled before the change: the change command never starts.
	host := &fakeHost{manager: managerApt, candidate: aptCandidate, simulation: aptInstall}
	plan := host.item(context.Background(), t, false, present, "")
	ctx, cancel := context.WithCancel(context.Background())
	item := &packageItem{name: "web", present: true, options: PackageOptions{
		Run: func(c context.Context, path string, args ...string) (programResult, error) {
			result, err := host.run(c, path, args...)
			if path == aptGet && args[0] == "-s" {
				cancel()
			}
			return result, err
		}}}
	changed, err := item.Apply(ctx, packageObservation{manager: managerApt})
	if changed || !errors.Is(err, context.Canceled) || host.changed() != 0 {
		t.Fatalf("changed=%v err=%v", changed, err)
	}

	// Cancelled during the change: the program's context stays alive and the
	// result says what is there.
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	host.onChange = func(program context.Context) {
		cancel()
		if program.Err() != nil {
			t.Error("a started change must not be stopped")
		}
	}
	if result := host.item(ctx, t, true, present, plan.Fingerprint); result.Status != configv1.StatusChanged {
		t.Fatalf("result = %+v %+v", result, result.Error)
	}
}

func TestPackageFailedChange(t *testing.T) {
	for output, want := range map[string]struct {
		class   configv1.ErrorClass
		changed bool
	}{
		"E: Failed to fetch http://x\n":            {configv1.ClassIOError, false},
		"write error: No space left on device\n":   {configv1.ClassInsufficientResources, true},
		"secret-output from a maintainer script\n": {configv1.ClassPreconditionFailed, true},
	} {
		host := &fakeHost{manager: managerApt, candidate: aptCandidate, simulation: aptInstall,
			changes: []programResult{{code: 100, output: output}}}
		result := apply(t, host, present)
		if result.Error == nil || result.Error.Class != want.class || result.HostMayHaveChanged != want.changed {
			t.Errorf("%q: %+v %+v", output, result, result.Error)
		} else if strings.Contains(result.Error.Message, "secret-output") {
			t.Error("program output left the host")
		}
	}
}

func TestRunProgram(t *testing.T) {
	created := filepath.Join(t.TempDir(), "created")
	result, err := runProgram(context.Background(), "/bin/sh", "-c", `echo "$LC_ALL $HOME ${USER:-none}"; : >"$0"; exit 3`, created)
	if err != nil || result.code != 3 || result.output != "C /root none\n" {
		t.Fatalf("result = %+v, %v", result, err)
	}
	info, err := os.Stat(created)
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v, %v", info.Mode(), err)
	}
	kept := &tail{max: 4}
	_, _ = kept.Write([]byte("abc"))
	_, _ = kept.Write([]byte("def"))
	if string(kept.data) != "cdef" || !kept.cut {
		t.Fatalf("tail = %q %v", kept.data, kept.cut)
	}
}

func TestDnfProtected(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.conf"), []byte("# note\nsetup\n\n dnf \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := dnfProtected(dir); !slices.Equal(got, []string{"setup", "dnf"}) {
		t.Fatalf("protected = %q", got)
	}
}
