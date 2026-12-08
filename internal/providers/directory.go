package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// DirectoryType is the provider of directory items (ADR-0010).
func DirectoryType(options FileOptions) Type {
	if options.Base == "" {
		options.Base = "/"
	}
	if options.Refused == nil {
		options.Refused = RefusedDirectory
	}
	return func(raw json.RawMessage) (Resource, error) {
		spec, err := configv1.ParseDirectorySpec(raw)
		if err != nil {
			return nil, specFailure(err)
		}
		if options.Refused(spec.Path) {
			return nil, failure(configv1.ClassNotAllowed, "no item may manage this path")
		}
		return newDirectory(options, spec)
	}
}

// systemDirectories are refused whatever the host allows (ADR-0010 D4).
var systemDirectories = []string{
	"/", "/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/run", "/sbin",
	"/usr", "/usr/bin", "/usr/lib", "/usr/lib64", "/usr/local", "/usr/local/bin", "/usr/sbin",
	"/var", "/var/lib", "/var/log",
}

// RefusedDirectory reports a path no directory item may read or change: what
// RefusedPath reports, a system directory, and a directory that holds a
// refused path, whose owner or mode would decide who may replace it.
func RefusedDirectory(path string) bool {
	if RefusedPath(path) || slices.Contains(systemDirectories, path) {
		return true
	}
	protected := slices.Concat(executorTrees, hiddenTrees, []string{
		"/usr/local/bin/machinarchy-agent", "/etc/polkit-1/rules.d/50-machinarchy-agent.rules",
	})
	if slices.ContainsFunc(protected, func(held string) bool { return strings.HasPrefix(held, path+"/") }) {
		return true
	}
	// Parents of ephemeral mode's ledger, wherever the login user's home is.
	if strings.HasSuffix(path, "/.local") || strings.HasSuffix(path, "/.local/state") {
		return true
	}
	// Directories that hold units and enablement links of any service,
	// including the agent's and the executor's.
	name := filepath.Base(path)
	if name == "systemd" {
		return true
	}
	return slices.Contains(strings.Split(path, "/"), "systemd") &&
		(name == "system" || name == "user" || strings.HasSuffix(name, ".wants") || strings.HasSuffix(name, ".requires"))
}

type directory struct {
	options FileOptions
	path    string
	present bool
	owner   string
	group   string
	mode    uint32
}

func newDirectory(options FileOptions, spec configv1.DirectorySpec) (*directory, error) {
	d := &directory{options: options, path: spec.Path, present: spec.State == nil || *spec.State == configv1.StatePresent}
	if !d.present {
		return d, nil
	}
	value := func(given *string, fallback string) string {
		if given != nil {
			return *given
		}
		return fallback
	}
	d.owner, d.group = value(spec.Owner, configv1.DefaultOwner), value(spec.Group, configv1.DefaultGroup)
	mode, err := strconv.ParseUint(value(spec.Mode, configv1.DefaultDirectoryMode), 8, 32)
	if err != nil {
		return nil, failure(configv1.ClassInvalidSpec, "mode is not an octal number")
	}
	d.mode = uint32(mode)
	return d, nil
}

func (d *directory) Key() string { return d.path }

// directoryState is what was observed. The content is never read.
type directoryState struct {
	Exists bool   `json:"exists"`
	UID    uint32 `json:"uid"`
	GID    uint32 `json:"gid"`
	Mode   uint32 `json:"mode"`

	wantUID, wantGID     uint32
	ownerName, groupName string
}

func (s directoryState) Properties() any { return s }

func (d *directory) Observe(ctx context.Context) (Observation, error) {
	var state directoryState
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d.present {
		uid, gid, err := accountIDs(d.owner, d.group)
		if err != nil {
			return nil, err
		}
		state.wantUID, state.wantGID = uid, gid
	}
	missing, err := checkParents(d.options, d.path)
	if err != nil {
		return nil, err
	}
	if missing {
		if d.present {
			return nil, failure(configv1.ClassPreconditionFailed, "the parent directory is missing; it is never created")
		}
		return state, nil
	}
	info, err := os.Lstat(d.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return state, nil
	case err != nil:
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() {
		return nil, failure(configv1.ClassPreconditionFailed, "the path is not a directory")
	}
	state.Exists = true
	state.UID, state.GID = stat.Uid, stat.Gid
	state.Mode = uint32(stat.Mode) & 0o7777
	state.ownerName, state.groupName = userName(stat.Uid), groupName(stat.Gid)
	return state, nil
}

func (d *directory) Diff(observed Observation) []configv1.Change {
	state, ok := observed.(directoryState)
	if !ok {
		return nil
	}
	if state.Exists != d.present {
		from, to := configv1.StateAbsent, configv1.StatePresent
		if !d.present {
			from, to = to, from
		}
		return []configv1.Change{{Property: "state", From: from, To: to}}
	}
	if !d.present {
		return nil
	}
	var changes []configv1.Change
	if state.UID != state.wantUID {
		changes = append(changes, configv1.Change{Property: "owner", From: state.ownerName, To: d.owner})
	}
	if state.GID != state.wantGID {
		changes = append(changes, configv1.Change{Property: "group", From: state.groupName, To: d.group})
	}
	if state.Mode != d.mode {
		changes = append(changes, configv1.Change{Property: "mode", From: fmt.Sprintf("%04o", state.Mode), To: fmt.Sprintf("%04o", d.mode)})
	}
	return changes
}

// Apply creates, adjusts or removes the directory itself, never its content.
func (d *directory) Apply(ctx context.Context, observed Observation) (bool, error) {
	state, ok := observed.(directoryState)
	if !ok {
		return false, failure(configv1.ClassInternal, "wrong observation")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	parent := filepath.Dir(d.path)
	switch {
	case !d.present:
		// Rmdir removes an empty directory only.
		if err := syscall.Rmdir(d.path); err != nil {
			if errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST) {
				return false, failure(configv1.ClassPreconditionFailed, "the directory is not empty")
			}
			return false, err
		}
		return true, syncDir(parent)
	case !state.Exists:
		return d.create(state, parent)
	default:
		return d.adjust(state)
	}
}

// create stages the directory and renames it into place, so it never appears
// with another owner or mode.
func (d *directory) create(state directoryState, parent string) (bool, error) {
	staged, err := os.MkdirTemp(parent, ".machinarchy-*")
	if err != nil {
		return false, err
	}
	// Cleans up after a failure; a no-op after the rename.
	defer func() { _ = os.Remove(staged) }()
	handle, err := openDirectory(staged)
	if err != nil {
		return false, err
	}
	err = handle.Chown(int(state.wantUID), int(state.wantGID))
	if err == nil {
		err = errors.Join(handle.Chmod(os.FileMode(d.mode)), handle.Sync())
	}
	if err = errors.Join(err, handle.Close()); err != nil {
		return false, err
	}
	if err := os.Rename(staged, d.path); err != nil {
		return false, err
	}
	return true, syncDir(parent)
}

// adjust changes the existing directory through a handle. The mode in between
// grants nothing that both the old and the new mode do not.
func (d *directory) adjust(state directoryState) (changed bool, err error) {
	handle, err := openDirectory(d.path)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, handle.Close()) }()
	if state.UID != state.wantUID || state.GID != state.wantGID {
		if err := handle.Chmod(os.FileMode(state.Mode & d.mode & 0o777)); err != nil {
			return false, err
		}
		if err := handle.Chown(int(state.wantUID), int(state.wantGID)); err != nil {
			return true, err
		}
		changed = true
	}
	if err := handle.Chmod(os.FileMode(d.mode)); err != nil {
		return changed, err
	}
	return true, handle.Sync()
}

// openDirectory opens a directory and follows no link.
func openDirectory(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0) //nolint:gosec // G304: a checked target
}
