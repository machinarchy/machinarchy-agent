package rootexec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

var errBuildMismatch = errors.New("the build does not match the task")

// probe writes the command ID to a root-owned file in the state directory.
func (s *Service) probe(commandID string) (json.RawMessage, error) {
	if err := replaceFile(filepath.Join(s.stateDir, "probe"), 0o600, func(file *os.File) error {
		_, err := file.WriteString(commandID + "\n")
		return err
	}); err != nil {
		return nil, err
	}
	return json.Marshal(agentv1.ExecutorProbe{ExecutorVersion: s.version})
}

// upgrade receives the build the signed task names and puts it in place of the
// installed one, which it keeps as BinaryPath + ".previous".
func (s *Service) upgrade(input agentv1.ExecutorUpgradeInput, build io.Reader) (json.RawMessage, error) {
	lock, err := os.OpenFile(filepath.Join(s.stateDir, "upgrade.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600) //nolint:gosec // G304: fixed state path
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { //nolint:gosec // G115: a file descriptor fits an int
		return nil, fmt.Errorf("another upgrade is running: %w", err)
	}
	current, err := fileSum(s.binary)
	if err != nil {
		return nil, fmt.Errorf("read the installed executor: %w", err)
	}
	output := agentv1.ExecutorUpgrade{SHA256: input.SHA256, Unchanged: current == input.SHA256}
	staged, err := stage(s.binary, 0o755, func(file *os.File) error {
		sum := sha256.New()
		written, err := io.Copy(io.MultiWriter(file, sum), io.LimitReader(build, input.Size))
		if err != nil || written != input.Size || hex.EncodeToString(sum.Sum(nil)) != input.SHA256 {
			return errBuildMismatch
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(staged) }() // no-op after the rename
	if !output.Unchanged {
		if err := replaceFile(s.binary+".previous", 0o755, func(file *os.File) error {
			installed, err := os.Open(s.binary)
			if err != nil {
				return err
			}
			defer func() { _ = installed.Close() }()
			_, err = io.Copy(file, installed)
			return err
		}); err != nil {
			return nil, fmt.Errorf("keep the previous executor: %w", err)
		}
		if err := rename(staged, s.binary); err != nil {
			return nil, err
		}
	}
	return json.Marshal(output)
}

func fileSum(path string) (string, error) {
	file, err := os.Open(path) //nolint:gosec // G304: fixed binary path
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// stage writes a durable temporary file next to path.
func stage(path string, mode os.FileMode, fill func(*os.File) error) (string, error) {
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return "", err
	}
	err = fill(file)
	if err == nil {
		err = errors.Join(file.Chmod(mode), file.Sync())
	}
	if err = errors.Join(err, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

// rename moves a staged file into place and makes that durable.
func rename(staged, path string) error {
	if err := os.Rename(staged, path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path)) //nolint:gosec // G304: fixed paths
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func replaceFile(path string, mode os.FileMode, fill func(*os.File) error) error {
	staged, err := stage(path, mode, fill)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(staged) }() // no-op after the rename
	return rename(staged, path)
}
