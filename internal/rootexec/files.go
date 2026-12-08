package rootexec

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

const (
	maxConfigBytes = 64 << 10
	maxTrustedKeys = 8
)

// lines returns the non-empty, non-comment lines of a file in the
// configuration directory. The file and the directory must belong to the owner
// and not be writable by group or others, and the file must be regular.
func (s *Service) lines(name string) ([]string, error) {
	if err := s.private(s.configDir, os.Lstat); err != nil {
		return nil, err
	}
	// O_NONBLOCK: a FIFO must not block before it is refused.
	file, err := os.OpenFile(filepath.Join(s.configDir, name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // G304: fixed names in a fixed directory
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !s.ownedAndClosed(info) {
		return nil, fmt.Errorf("%s is not a root-owned file closed to others", name)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil || len(data) > maxConfigBytes {
		return nil, fmt.Errorf("%s cannot be read within its size limit", name)
	}
	var out []string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(nil, maxConfigBytes+1)
	for scanner.Scan() {
		if line := strings.TrimSpace(scanner.Text()); line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out, scanner.Err()
}

func (s *Service) private(path string, stat func(string) (os.FileInfo, error)) error {
	info, err := stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || !s.ownedAndClosed(info) {
		return errors.New("configuration directory is not a root-owned directory closed to others")
	}
	return nil
}

func (s *Service) ownedAndClosed(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == s.owner && info.Mode().Perm()&0o022 == 0
}

func (s *Service) trustedKeys() ([]ed25519.PublicKey, error) {
	lines, err := s.lines("trusted-keys")
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 || len(lines) > maxTrustedKeys {
		return nil, errors.New("trusted-keys needs 1 to 8 keys")
	}
	keys := make([]ed25519.PublicKey, 0, len(lines))
	for _, line := range lines {
		key, err := agentv1.ParsePublicKey(line)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, nil
}

func (s *Service) hostID() (string, error) {
	lines, err := s.lines("host-id")
	if err != nil {
		return "", err
	}
	if len(lines) != 1 || !agentv1.ValidIdentifier(lines[0]) {
		return "", errors.New("host-id needs one identifier")
	}
	return lines[0], nil
}

// taskAllowed: a missing, unreadable or unsafe allow list allows nothing. A
// configuration task is allowed by its scope lines only (ADR-0008 D3), which
// are returned, with the config.apply lines that say which groups a user item
// may give or take (ADR-0013 D8); a bare task name allows nothing.
func (s *Service) taskAllowed(task string) (allowed bool, scope, grants []scopeEntry) {
	lines, err := s.lines("allow")
	if err != nil {
		return false, nil, nil
	}
	if task == agentv1.TaskConfigObserve || task == agentv1.TaskConfigApply {
		scope = scopeOf(lines, task)
		return len(scope) > 0, scope, scopeOf(lines, agentv1.TaskConfigApply)
	}
	return slices.Contains(lines, task), nil, nil
}
