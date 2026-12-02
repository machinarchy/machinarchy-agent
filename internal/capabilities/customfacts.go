package capabilities

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// Custom facts are static key=value files the operator puts on the host
// (ADR-0005). They are read as data, never executed or sourced.
const (
	customFactsDir        = "/etc/machinarchy/facts.d"
	customFactsSuffix     = ".facts"
	maxCustomFactFiles    = 16
	maxCustomFactFileSize = 8 << 10
	// maxCustomFactEntries bounds the directory listing.
	maxCustomFactEntries = 1024
)

var customFactKey = regexp.MustCompile(`^[a-z0-9]([a-z0-9_.-]*[a-z0-9])?$`)

type customFacts struct {
	facts map[string]string
	// truncated: some input was left out.
	truncated bool
	// skipped names what had input left out, for the log.
	skipped []string
}

func (c *customFacts) skip(name string) {
	c.truncated = true
	if !slices.Contains(c.skipped, name) {
		c.skipped = append(c.skipped, name)
	}
}

// rootOwned is the trust rule: owned by root and not writable by group or
// others.
func rootOwned(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0 && info.Mode().Perm()&0o022 == 0
}

// readCustomFacts reads the *.facts files of dir in name order; a later key
// wins. A missing directory means no custom facts.
func readCustomFacts(dir string, trusted func(fs.FileInfo) bool) customFacts {
	var out customFacts
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out
	}
	if err != nil || !info.IsDir() || !trusted(info) {
		out.skip(dir)
		return out
	}
	handle, err := os.Open(dir) // #nosec G304 -- fixed directory.
	if err != nil {
		out.skip(dir)
		return out
	}
	entries, err := handle.ReadDir(maxCustomFactEntries + 1)
	_ = handle.Close()
	if (err != nil && !errors.Is(err, io.EOF)) || len(entries) > maxCustomFactEntries {
		out.skip(dir)
		return out
	}
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), customFactsSuffix) {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	if len(names) > maxCustomFactFiles {
		out.skip(names[maxCustomFactFiles])
		names = names[:maxCustomFactFiles]
	}
	for _, name := range names {
		data, ok := readTrustedFile(filepath.Join(dir, name), trusted)
		if !ok {
			out.skip(name)
			continue
		}
		out.parse(name, data)
	}
	return out
}

// readTrustedFile reads a whole regular, trusted file within the size bound.
// The checks are made on the opened file; symbolic links are refused and a
// FIFO does not block.
func readTrustedFile(path string, trusted func(fs.FileInfo) bool) ([]byte, bool) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) // #nosec G304 -- entry of the fixed directory.
	if err != nil {
		return nil, false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !trusted(info) {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, maxCustomFactFileSize+1))
	return data, err == nil && len(data) <= maxCustomFactFileSize
}

func (c *customFacts) parse(name string, data []byte) {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || len(key) > agentv1.MaxCustomFactKey || !customFactKey.MatchString(key) || !validFactValue(value) {
			c.skip(name)
			continue
		}
		if _, set := c.facts[key]; !set && len(c.facts) >= agentv1.MaxCustomFacts {
			c.skip(name)
			continue
		}
		if c.facts == nil {
			c.facts = map[string]string{}
		}
		c.facts[key] = value
	}
}

func validFactValue(value string) bool {
	return value != "" && len(value) <= agentv1.MaxCustomFactValue && utf8.ValidString(value) &&
		!strings.ContainsFunc(value, unicode.IsControl)
}
