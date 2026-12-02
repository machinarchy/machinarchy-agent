package capabilities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

func TestParsePackages(t *testing.T) {
	got, truncated := parsePackages(agentv1.PackageManagerDpkg,
		"installed\tzsh\t5.9-1\tamd64\ninstalled\tbash\t5.2+b1\tamd64\nconfig-files\told\t1\tamd64\nnot-installed\tgone\t\t\n")
	want := []agentv1.Package{{Name: "bash", Version: "5.2+b1", Architecture: "amd64"}, {Name: "zsh", Version: "5.9-1", Architecture: "amd64"}}
	if !reflect.DeepEqual(got, want) || truncated {
		t.Fatalf("dpkg = %+v, %v", got, truncated)
	}
	got, truncated = parsePackages(agentv1.PackageManagerRPM,
		"bash\t(none)\t5.2-1.fc41\tx86_64\nshadow\t2\t4.15-1\tx86_64\ngpg-pubkey\t(none)\tabc-1\t(none)\nbasesystem\t(none)\t11-1\t(none)\n")
	want = []agentv1.Package{
		{Name: "basesystem", Version: "11-1"},
		{Name: "bash", Version: "5.2-1.fc41", Architecture: "x86_64"},
		{Name: "shadow", Version: "2:4.15-1", Architecture: "x86_64"},
	}
	if !reflect.DeepEqual(got, want) || truncated {
		t.Fatalf("rpm = %+v, %v", got, truncated)
	}
}

func TestParsePackagesReportsWhatItLeavesOut(t *testing.T) {
	for name, line := range map[string]string{
		"short line":    "installed\tx",
		"long name":     "installed\t" + strings.Repeat("n", agentv1.MaxPackageName+1) + "\t1\tamd64",
		"no version":    "installed\tx\t\tamd64",
		"control":       "installed\tx\x1b\t1\tamd64",
		"long arch":     "installed\tx\t1\t" + strings.Repeat("a", agentv1.MaxPackageArchitecture+1),
		"invalid UTF-8": "installed\t\xff\t1\tamd64",
	} {
		got, truncated := parsePackages(agentv1.PackageManagerDpkg, line+"\ninstalled\tok\t1\tamd64\n")
		if len(got) != 1 || !truncated {
			t.Errorf("%s: %+v, %v", name, got, truncated)
		}
	}
	var many strings.Builder
	for i := range agentv1.MaxPackages + 1 {
		fmt.Fprintf(&many, "installed\tp%05d\t1\tall\n", i)
	}
	if got, truncated := parsePackages(agentv1.PackageManagerDpkg, many.String()); len(got) != agentv1.MaxPackages || !truncated {
		t.Fatalf("count bound: %d, %v", len(got), truncated)
	}
}

// fakeSource runs a shell script standing in for the package manager.
func fakeSource(t *testing.T, body string) packageSource {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dpkg-query")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return func() (packageCommand, error) {
		return packageCommand{manager: agentv1.PackageManagerDpkg, path: path}, nil
	}
}

func packagesOutput(t *testing.T, capability Capability) (agentv1.SystemPackages, int) {
	t.Helper()
	output, err := capability.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var list agentv1.SystemPackages
	if err := json.Unmarshal(output, &list); err != nil {
		t.Fatal(err)
	}
	return list, len(output)
}

func TestSystemPackagesOutputIsBounded(t *testing.T) {
	source := fakeSource(t, `i=1000; while [ $i -lt 1400 ]; do printf 'installed\tp%s\t1.0\tamd64\n' $i; i=$((i+1)); done`)
	list, _ := packagesOutput(t, systemPackages(source, 0))
	if len(list.Packages) != 400 || list.Truncated || list.Manager != agentv1.PackageManagerDpkg || list.CollectedAt.IsZero() {
		t.Fatalf("full list: %d, %v", len(list.Packages), list.Truncated)
	}
	list, size := packagesOutput(t, systemPackages(source, 2048))
	if size > 2048 || len(list.Packages) == 0 || len(list.Packages) >= 400 || !list.Truncated || list.Packages[0].Name != "p1000" {
		t.Fatalf("limited: %d bytes, %d packages, %v", size, len(list.Packages), list.Truncated)
	}
}

func TestSystemPackagesMarksCutManagerOutput(t *testing.T) {
	source := fakeSource(t, fmt.Sprintf(`printf 'installed\tok\t1\tamd64\n'; head -c %d /dev/zero | tr '\0' x`, maxPackageManagerOutput))
	list, _ := packagesOutput(t, systemPackages(source, 0))
	if len(list.Packages) != 1 || !list.Truncated {
		t.Fatalf("cut output: %d, %v", len(list.Packages), list.Truncated)
	}
}

func TestSystemPackagesFailsRatherThanReportNothing(t *testing.T) {
	for name, source := range map[string]packageSource{
		"manager fails": fakeSource(t, `printf 'installed\tok\t1\tamd64\n'; exit 2`),
		"empty":         fakeSource(t, "exit 0"),
		"no manager":    func() (packageCommand, error) { return packageCommand{}, errors.New("none") },
	} {
		if output, err := systemPackages(source, 0).Execute(context.Background(), json.RawMessage(`{}`)); err == nil {
			t.Errorf("%s: output %s", name, output)
		}
	}
}

func TestSystemPackagesHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := systemPackages(fakeSource(t, "exec sleep 10"), 0).Execute(ctx, json.RawMessage(`{}`))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
}
