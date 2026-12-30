package rootexec

import (
	"strings"
	"testing"
)

func TestMergeAllowList(t *testing.T) {
	const hand = "# mine\nconfig.apply file /etc/motd\n"
	pasted := "config.observe file /etc/nginx/nginx.conf\nconfig.apply file /etc/motd\n"
	block := allowBegin + "\n" + allowAssignments + "\nconfig.observe file /etc/nginx/nginx.conf\n" + allowEnd + "\n"

	got, err := MergeAllowList(hand, pasted)
	if err != nil || got != hand+block {
		t.Fatalf("first merge = %q, %v", got, err)
	}
	if again, err := MergeAllowList(got, pasted); err != nil || again != got {
		t.Fatalf("the same paste twice changed the list: %q, %v", again, err)
	}

	// Lines around the block, and the section of --allow, stay as they are.
	list := "a\n" + allowBegin + "\n" + allowExtra + "\nexecutor.probe\n" + allowEnd + "\n# after, no newline"
	got, err = MergeAllowList(list, "system.facts")
	want := "a\n" + allowBegin + "\n" + allowAssignments + "\nsystem.facts\n" + allowExtra + "\nexecutor.probe\n" + allowEnd + "\n# after, no newline"
	if err != nil || got != want {
		t.Fatalf("merge into a block = %q, %v", got, err)
	}

	// A damaged block, or one with a note, is somebody's own text.
	for _, mine := range []string{allowBegin + "\nexecutor.probe\n", allowBegin + "\n# my note\n" + allowEnd + "\n"} {
		got, err = MergeAllowList(mine, "system.facts")
		if err != nil || !strings.HasPrefix(got, mine) || !strings.HasSuffix(got, allowAssignments+"\nsystem.facts\n"+allowEnd+"\n") {
			t.Fatalf("merge after %q = %q, %v", mine, got, err)
		}
	}

	// Nothing to add: not one byte changes.
	if got, err = MergeAllowList("x", "\n# note\n"); err != nil || got != "x" {
		t.Fatalf("empty paste = %q, %v", got, err)
	}
	if _, err = MergeAllowList(strings.Repeat("#", maxConfigBytes), "system.facts"); err == nil {
		t.Fatal("a list over the size the service reads was written")
	}
}

func TestMergeAllowListRefuses(t *testing.T) {
	for _, line := range []string{
		"exec.run", "executor.upgrade", "config.apply", "config.observe",
		"nonsense", "executor.probe x", "config.apply file /etc/", "config.apply directory /srv/",
		"config.apply file etc/motd", "config.apply file /etc/../root", "config.apply file",
		"config.apply cron x", "config.apply package ng*", "config.apply service nginx",
		"config.apply group a b", " system.facts", "system.facts ", "config.apply file /etc/a\x1b[2J",
		"config.apply file /etc/a\u200bb", "config.apply file /" + strings.Repeat("a", maxAllowLineBytes),
	} {
		if got, err := MergeAllowList("", "system.facts\n"+line); err == nil {
			t.Errorf("%q was accepted: %q", line, got)
		}
	}
	for _, line := range []string{
		"executor.probe", "system.facts", "config.observe file /etc/a b", "config.apply directory /srv/app",
		"config.apply package nginx", "config.apply service nginx.service", "config.apply user app", "config.apply group www-data",
	} {
		if _, err := MergeAllowList("", line); err != nil {
			t.Errorf("%q was refused: %v", line, err)
		}
	}
}

// A blob pasted in the wrong place holds the enrolment token.
func TestMergeAllowListDoesNotEchoALine(t *testing.T) {
	const secret = "TUFDSElOQVJDSFlfQUdFTlRfRU5ST0xMTUVOVF9UT0tFTj14"
	for _, line := range []string{secret, "config.apply file /" + secret + "/", " " + secret, secret + strings.Repeat("a", maxAllowLineBytes)} {
		_, err := MergeAllowList("", "system.facts\n"+line)
		if err == nil || strings.Contains(err.Error(), secret) || !strings.HasPrefix(err.Error(), "line 2 of ") {
			t.Errorf("error = %v", err)
		}
	}
}
