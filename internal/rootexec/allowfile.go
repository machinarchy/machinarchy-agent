package rootexec

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// The marked block of the allow list (ADR-0016 §2). The controller's hosts
// prepare reads and writes the same block (ADR-133 §4), so these lines are
// exactly its lines.
const (
	allowBegin       = "# machinarchy: begin. hosts prepare changes only what stands between these two lines."
	allowEnd         = "# machinarchy: end"
	allowAssignments = "# from assignments"
	allowExtra       = "# added with --allow"

	maxAllowLineBytes = configv1.MaxPathBytes + 64
)

// MergeAllowList returns list with the pasted lines added to its marked block.
// Lines outside the block stay byte for byte, a line the list has already is
// not added again, and without anything to add the list is returned as it is.
// Empty lines and lines that start with "#" are ignored; any other line that
// checkAllowLine refuses refuses them all. The
// error names a refused line by its number only: it may be a misplaced blob,
// which holds the enrolment token.
func MergeAllowList(list, pasted string) (string, error) {
	block := parseAllowList(list)
	have := slices.Concat(activeLines(block.before), activeLines(block.after), block.assignments, block.extra)
	added := false
	for i, line := range strings.Split(pasted, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if err := checkAllowLine(line); err != nil {
			return "", fmt.Errorf("line %d of the lines for the allow list %w", i+1, err)
		}
		if !slices.Contains(have, line) {
			have = append(have, line)
			block.assignments = append(block.assignments, line)
			added = true
		}
	}
	if !added {
		return list, nil
	}
	merged := block.String()
	if len(merged) > maxConfigBytes {
		return "", errors.New("the allow list would grow over the size the root service reads")
	}
	return merged, nil
}

// checkAllowLine refuses what a paste may not add: a line the root service
// would not read as written, a folder, and the tasks that give whoever holds
// the controller's signing key all of root. Those are written by hand.
func checkAllowLine(line string) error {
	refuse := errors.New
	if len(line) > maxAllowLineBytes {
		return fmt.Errorf("is longer than %d bytes", maxAllowLineBytes)
	}
	unprintable := func(r rune) bool {
		return !unicode.IsPrint(r) || r == 0x2800 || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
	}
	if line != strings.TrimSpace(line) || !utf8.ValidString(line) || strings.ContainsFunc(line, unprintable) {
		return refuse("has an invisible character or a space at its start or end")
	}
	task, target, scoped := strings.Cut(line, " ")
	if !scoped {
		if task != agentv1.TaskExecutorProbe && task != agentv1.CapabilitySystemFacts {
			return refuse("is not a task a paste may allow")
		}
		return nil
	}
	if task != agentv1.TaskConfigObserve && task != agentv1.TaskConfigApply {
		return refuse("is not a task a paste may allow")
	}
	itemType, key, _ := strings.Cut(target, " ")
	switch itemType {
	case configv1.TypeFile, configv1.TypeDirectory:
		if strings.HasSuffix(key, "/") {
			return refuse("covers a folder: write it into the list by hand if that is wanted")
		}
	case configv1.TypePackage, configv1.TypeService, configv1.TypeUser, configv1.TypeGroup:
	default:
		return refuse("names no type of item")
	}
	if !validScope(itemType, key) {
		return refuse("does not name one exact target")
	}
	return nil
}

type allowList struct {
	before, after      string // everything outside the block, as it was
	assignments, extra []string
}

// parseAllowList takes a list apart. A block whose marks are damaged, or that
// holds a note, counts as written by hand.
func parseAllowList(text string) allowList {
	whole := allowList{before: text}
	// The last pair counts: what stands before it is an older, damaged one.
	// The added newlines make a mark match a whole line only.
	begin := strings.LastIndex("\n"+text+"\n", "\n"+allowBegin+"\n")
	if begin < 0 {
		return whole
	}
	length := strings.Index("\n"+text[begin:]+"\n", "\n"+allowEnd+"\n")
	if length < 0 {
		return whole
	}
	end := begin + length
	out := allowList{before: text[:begin], after: strings.TrimPrefix(text[end+len(allowEnd):], "\n")}
	target := &out.extra
	for _, line := range strings.Split(text[begin+len(allowBegin):end], "\n") {
		switch line = strings.TrimSpace(line); {
		case line == "":
		case line == allowAssignments:
			target = &out.assignments
		case line == allowExtra:
			target = &out.extra
		case strings.HasPrefix(line, "#"):
			return whole
		default:
			*target = append(*target, line)
		}
	}
	return out
}

func (l allowList) String() string {
	var out strings.Builder
	out.WriteString(l.before)
	if l.before != "" && !strings.HasSuffix(l.before, "\n") {
		out.WriteString("\n")
	}
	out.WriteString(allowBegin + "\n")
	for _, part := range []struct {
		title string
		lines []string
	}{{allowAssignments, l.assignments}, {allowExtra, l.extra}} {
		if len(part.lines) == 0 {
			continue
		}
		out.WriteString(part.title + "\n")
		for _, line := range part.lines {
			out.WriteString(line + "\n")
		}
	}
	out.WriteString(allowEnd + "\n")
	out.WriteString(l.after)
	return out.String()
}

// activeLines reads lines as the root service does.
func activeLines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}
