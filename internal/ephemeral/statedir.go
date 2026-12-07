package ephemeral

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// maxLedgerEntries bounds the replay ledger. An entry lives until its request
// has been expired for MaxClockSkew, so at most about 17 minutes.
const maxLedgerEntries = 16384

// maxTaskLogBytes rotates tasks.log, keeping one older file. It stays below
// the smallest output file cap, which also limits the supervisor's writes.
const maxTaskLogBytes = 512 << 10

var (
	rootPattern   = regexp.MustCompile(`^/[A-Za-z0-9._/-]{0,255}$`)
	errLedgerFull = errors.New("replay ledger is full")
)

// ValidStateRoot accepts "" (the default under the login user's home) or an
// absolute path of [A-Za-z0-9._/-] without "..".
func ValidStateRoot(root string) bool {
	return root == "" || (rootPattern.MatchString(root) && !strings.Contains(root, ".."))
}

// stateDir is ROOT/exec. The old shell runner owns ROOT/ops; nothing here
// reads or changes it.
type stateDir struct{ path string }

func openStateDir(root string) (*stateDir, error) {
	if root == "" {
		home := os.Getenv("HOME")
		if !filepath.IsAbs(home) {
			return nil, errors.New("HOME is not set")
		}
		root = filepath.Join(home, ".local", "state", "machinarchy")
	}
	if err := stateRoot(root); err != nil {
		return nil, err
	}
	dir := &stateDir{path: filepath.Join(root, "exec")}
	for _, path := range []string{dir.path, dir.ledgerDir(), dir.opsDir()} {
		if err := privateDir(path); err != nil {
			return nil, err
		}
	}
	return dir, nil
}

// ownDir creates path if needed and returns it when it is a directory of this
// user.
func ownDir(path string, stat func(string) (os.FileInfo, error)) (os.FileInfo, error) {
	if err := os.MkdirAll(path, 0o700); err != nil { //nolint:gosec // G703: the root argument is validated
		return nil, fmt.Errorf("create state directory: %w", err)
	}
	info, err := stat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect state directory: %w", err)
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok || int(owner.Uid) != os.Geteuid() {
		return nil, errors.New("state directory is not a directory owned by this user")
	}
	return info, nil
}

// stateRoot checks the configured root, which may hold other things: only
// write access of others is taken away. A shared (sticky) directory is refused
// rather than changed.
func stateRoot(path string) error {
	info, err := ownDir(path, os.Stat)
	if err != nil || info.Mode().Perm()&0o022 == 0 {
		return err
	}
	if info.Mode()&os.ModeSticky != 0 {
		return errors.New("state root is a shared directory")
	}
	return os.Chmod(path, info.Mode().Perm()&^0o022) //nolint:gosec // G302, G703: only removes write bits on a validated directory
}

// privateDir makes path a real directory of this user with mode 0700.
func privateDir(path string) error {
	info, err := ownDir(path, os.Lstat)
	if err != nil || info.Mode().Perm() == 0o700 {
		return err
	}
	if err := os.Chmod(path, 0o700); err != nil { //nolint:gosec // G302: a directory needs its x bit
		return fmt.Errorf("restrict state directory: %w", err)
	}
	return nil
}

func (d *stateDir) ledgerDir() string { return filepath.Join(d.path, "ledger") }
func (d *stateDir) opsDir() string    { return filepath.Join(d.path, "ops") }

// lockFile takes an advisory lock that the kernel drops when the process
// ends. Without wait, it fails with EWOULDBLOCK when the lock is held.
func lockFile(path string, wait bool) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600) //nolint:gosec // G304: validated state paths
	if err != nil {
		return nil, fmt.Errorf("open lock: %w", err)
	}
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	for {
		err = syscall.Flock(int(file.Fd()), how) //nolint:gosec // G115: a file descriptor fits an int
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("lock: %w", err)
	}
	return file, nil
}

// lockHeld reports whether another open file holds the lock.
func lockHeld(path string) bool {
	if _, err := os.Lstat(path); err != nil {
		return false
	}
	file, err := lockFile(path, false)
	if err != nil {
		return true // when in doubt, the owner is alive
	}
	_ = file.Close()
	return false
}

// recordCommand adds commandID to the ledger, one file per ID whose
// modification time is the request's expiry. It returns fs.ErrExist for a
// replay. The lock makes pruning, the bound and the insert one step across
// concurrent executors.
func (d *stateDir) recordCommand(commandID string, expires, now time.Time) error {
	if !agentv1.ValidIdentifier(commandID) {
		return errors.New("command ID is invalid")
	}
	lock, err := lockFile(filepath.Join(d.path, "ledger.lock"), true)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	entries, err := os.ReadDir(d.ledgerDir())
	if err != nil {
		return fmt.Errorf("read ledger: %w", err)
	}
	live := 0
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Add(agentv1.MaxClockSkew).Before(now) {
			if err := os.Remove(filepath.Join(d.ledgerDir(), entry.Name())); err != nil {
				return fmt.Errorf("prune ledger: %w", err)
			}
			continue
		}
		live++
	}
	path := filepath.Join(d.ledgerDir(), commandID)
	if _, err := os.Lstat(path); err == nil {
		return fs.ErrExist
	}
	if live >= maxLedgerEntries {
		return errLedgerFull
	}
	// The entry appears with its expiry already set: one without it would be
	// pruned while the request is still valid. The lock allows one name for the
	// new file, and makes the check above hold at the rename.
	staged := filepath.Join(d.path, "ledger.new")
	file, err := os.OpenFile(staged, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600) //nolint:gosec // G304: validated state paths
	if err != nil {
		return fmt.Errorf("record command: %w", err)
	}
	defer func() { _ = os.Remove(staged) }() // no-op after the rename
	if err := errors.Join(os.Chtimes(staged, expires, expires), file.Sync(), file.Close()); err != nil {
		return fmt.Errorf("record command: %w", err)
	}
	// Durable before the task starts, so a replay after a reboot is refused.
	if err := os.Rename(staged, path); err != nil {
		return fmt.Errorf("record command: %w", err)
	}
	if err := syncDir(d.ledgerDir()); err != nil {
		return fmt.Errorf("record command: %w", err)
	}
	return nil
}

func syncDir(path string) error {
	dir, err := os.Open(path) //nolint:gosec // G304: validated state paths
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// Task log outcomes.
const (
	outcomeSucceeded = "succeeded"
	outcomeFailed    = "failed"
	outcomeTimedOut  = "timed_out"
	outcomeCancelled = "cancelled"
	outcomeLost      = "lost"
)

func outcome(exitCode int, timedOut, cancelled bool) string {
	switch {
	case timedOut:
		return outcomeTimedOut
	case cancelled:
		return outcomeCancelled
	case exitCode != 0:
		return outcomeFailed
	}
	return outcomeSucceeded
}

// logTask appends one owner-only line per task: never argv or output. A log
// that cannot be written does not change the result of a task.
func (d *stateDir) logTask(at time.Time, task, operationID, result string) {
	path := filepath.Join(d.path, "tasks.log")
	lock, err := lockFile(path+".lock", true)
	if err != nil {
		return
	}
	defer func() { _ = lock.Close() }()
	if info, err := os.Lstat(path); err == nil && info.Size() >= maxTaskLogBytes {
		_ = os.Rename(path, path+".1") //nolint:errcheck // a failed rotation only leaves a longer log
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600) //nolint:gosec // G304: validated state paths
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(file, "%s task=%s operation=%s outcome=%s\n", at.UTC().Format(time.RFC3339), task, operationID, result)
	_ = file.Close()
}
