package capabilities

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// notWritableByOthers is rootOwned without the owner, which tests cannot set.
func notWritableByOthers(info fs.FileInfo) bool { return info.Mode().Perm()&0o022 == 0 }

func factsDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCustomFactsAreReadAsData(t *testing.T) {
	dir := factsDir(t, map[string]string{
		"10-base.facts": "# comment\n\nrole = web \r\ntier=gold\nshell=$(id) `id` \"x\"\nurl=a=b\n",
		"20-over.facts": "tier=silver\n",
		"notes.txt":     "ignored=yes\n",
	})
	got := readCustomFacts(dir, notWritableByOthers)
	want := map[string]string{"role": "web", "tier": "silver", "shell": "$(id) `id` \"x\"", "url": "a=b"}
	if !reflect.DeepEqual(got.facts, want) || got.truncated || got.skipped != nil {
		t.Fatalf("custom facts = %+v, want %v", got, want)
	}
}

func TestCustomFactsLeaveOutInvalidInput(t *testing.T) {
	long := strings.Repeat("k", agentv1.MaxCustomFactKey+1)
	for name, line := range map[string]string{
		"no separator": "role", "upper-case key": "Role=web", "bad key end": "role.=web", "long key": long + "=x",
		"empty value": "role=", "long value": "role=" + strings.Repeat("v", agentv1.MaxCustomFactValue+1),
		"control character": "role=a\x00b", "invalid UTF-8": "role=\xff",
	} {
		got := readCustomFacts(factsDir(t, map[string]string{"a.facts": line + "\nok=1\n"}), notWritableByOthers)
		if !reflect.DeepEqual(got.facts, map[string]string{"ok": "1"}) || !got.truncated {
			t.Errorf("%s: custom facts = %+v", name, got)
		}
	}
}

func TestCustomFactsAreBounded(t *testing.T) {
	var lines strings.Builder
	for i := range agentv1.MaxCustomFacts + 5 {
		fmt.Fprintf(&lines, "k%02d=v\n", i)
	}
	got := readCustomFacts(factsDir(t, map[string]string{"a.facts": lines.String() + "k00=override\n"}), notWritableByOthers)
	if len(got.facts) != agentv1.MaxCustomFacts || !got.truncated || got.facts["k00"] != "override" {
		t.Fatalf("count: %d truncated %v k00 %q", len(got.facts), got.truncated, got.facts["k00"])
	}

	files := map[string]string{}
	for i := range maxCustomFactFiles + 2 {
		files[fmt.Sprintf("f%02d.facts", i)] = fmt.Sprintf("k%02d=v\n", i)
	}
	got = readCustomFacts(factsDir(t, files), notWritableByOthers)
	if len(got.facts) != maxCustomFactFiles || !got.truncated {
		t.Fatalf("files: %+v", got)
	}

	got = readCustomFacts(factsDir(t, map[string]string{"a.facts": "k=v\n" + strings.Repeat("#", maxCustomFactFileSize)}), notWritableByOthers)
	if got.facts != nil || !got.truncated {
		t.Fatalf("oversized file: %+v", got)
	}
}

func TestCustomFactsRefuseUntrustedFiles(t *testing.T) {
	outside := filepath.Join(factsDir(t, map[string]string{"x": "stolen=1\n"}), "x")
	dir := factsDir(t, map[string]string{"writable.facts": "bad=1\n", "ok.facts": "ok=1\n"})
	if err := os.Chmod(filepath.Join(dir, "writable.facts"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.facts")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe.facts"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.facts"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := readCustomFacts(dir, notWritableByOthers)
	want := []string{"link.facts", "pipe.facts", "sub.facts", "writable.facts"}
	if !reflect.DeepEqual(got.facts, map[string]string{"ok": "1"}) || !got.truncated || !reflect.DeepEqual(got.skipped, want) {
		t.Fatalf("custom facts = %+v", got)
	}

	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if got := readCustomFacts(dir, notWritableByOthers); got.facts != nil || !got.truncated {
		t.Fatalf("writable directory: %+v", got)
	}
	link := filepath.Join(t.TempDir(), "facts.d")
	if err := os.Symlink(factsDir(t, map[string]string{"a.facts": "a=1\n"}), link); err != nil {
		t.Fatal(err)
	}
	if got := readCustomFacts(link, notWritableByOthers); got.facts != nil || !got.truncated {
		t.Fatalf("linked directory: %+v", got)
	}
}

func TestCustomFactsMissingDirectoryAndOwner(t *testing.T) {
	if got := readCustomFacts(filepath.Join(t.TempDir(), "none"), rootOwned); got.facts != nil || got.truncated {
		t.Fatalf("missing directory: %+v", got)
	}
	if os.Getuid() == 0 {
		t.Skip("running as root: every test file is root-owned")
	}
	if got := readCustomFacts(factsDir(t, map[string]string{"a.facts": "a=1\n"}), rootOwned); got.facts != nil || !got.truncated {
		t.Fatalf("not root-owned: %+v", got)
	}
}

func TestFactsOutputDropsCustomFactsLast(t *testing.T) {
	custom := map[string]string{}
	for i := range agentv1.MaxCustomFacts {
		custom[fmt.Sprintf("k%02d", i)] = strings.Repeat("<", agentv1.MaxCustomFactValue) // 6 bytes each in JSON
	}
	output, err := marshalFacts(agentv1.SystemFacts{
		Custom: custom, Disks: []agentv1.DiskFacts{{Mount: "/"}}, Interfaces: []agentv1.InterfaceFacts{{Name: "eth0"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var facts agentv1.SystemFacts
	if err := json.Unmarshal(output, &facts); err != nil {
		t.Fatal(err)
	}
	if len(output) > maxFactsBytes || facts.Disks != nil || facts.Interfaces != nil || !facts.CustomTruncated ||
		len(facts.Custom) == 0 || len(facts.Custom) >= agentv1.MaxCustomFacts || facts.Custom["k00"] == "" {
		t.Fatalf("%d bytes, %d custom, truncated %v", len(output), len(facts.Custom), facts.CustomTruncated)
	}
	if len(custom) != agentv1.MaxCustomFacts {
		t.Fatal("the caller's map was changed")
	}
}
