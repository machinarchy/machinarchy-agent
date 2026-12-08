package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// maxExistingBytes bounds the file a file item reads and replaces.
const maxExistingBytes = 16 << 20

// FileOptions are what tests change, for file and directory items. The zero value is a real host: every
// directory from "/" must belong to root.
type FileOptions struct {
	// Base is the directory from which parents are checked; "" is "/".
	Base string
	// Owner is the only user who may own or write a parent; 0 is root.
	Owner uint32
	// Refused reports a path no item may touch; nil is RefusedPath.
	Refused func(path string) bool
}

// FileType is the provider of file items.
func FileType(options FileOptions) Type {
	if options.Base == "" {
		options.Base = "/"
	}
	if options.Refused == nil {
		options.Refused = RefusedPath
	}
	return func(raw json.RawMessage) (Resource, error) {
		spec, err := configv1.ParseFileSpec(raw)
		if err != nil {
			return nil, specFailure(err)
		}
		if options.Refused(spec.Path) {
			return nil, failure(configv1.ClassNotAllowed, "no item may manage this path")
		}
		return newFile(options, spec)
	}
}

func specFailure(err error) *Failure {
	class := configv1.ClassInvalidSpec
	var refusals configv1.Errors
	if errors.As(err, &refusals) && slices.ContainsFunc(refusals, func(r configv1.FieldError) bool {
		return r.Code == configv1.CodeUnsupportedItem
	}) {
		class = configv1.ClassUnsupportedItem
	}
	// Errors name fields and codes, never a submitted value.
	return failure(class, err.Error())
}

var (
	// executorTrees hold the binaries, rollback copies, keys, allow list,
	// ledger and state of the executor and the agent.
	executorTrees = []string{
		"/etc/machinarchy", "/etc/machinarchy-agent", "/run/machinarchy",
		"/usr/local/lib/machinarchy-agent", "/usr/local/libexec/machinarchy", "/var/lib/machinarchy-agent", "/var/lib/machinarchy-executor",
		"/var/lib/private/machinarchy-agent", "/var/lib/private/machinarchy-executor",
	}
	// hiddenTrees are private or empty views in the service sandbox, or kernel
	// interfaces (ADR-0008 D2).
	hiddenTrees = []string{"/home", "/proc", "/root", "/run/user", "/sys", "/tmp", "/var/tmp"}
)

// RefusedPath reports a path no file item may read or change, whatever the
// host allows.
func RefusedPath(path string) bool {
	for _, tree := range slices.Concat(executorTrees, hiddenTrees) {
		if path == tree || strings.HasPrefix(path, tree+"/") {
			return true
		}
	}
	// The agent binary and its kept builds.
	if strings.HasPrefix(path, "/usr/local/bin/machinarchy-agent") {
		return true
	}
	// The polkit rule that grants the agent its service rights, and the
	// installer's staging copy of it.
	if strings.HasPrefix(path, "/etc/polkit-1/rules.d/50-machinarchy-agent.") ||
		strings.HasPrefix(path, "/etc/polkit-1/rules.d/.50-machinarchy-agent.") {
		return true
	}
	// Ephemeral mode's ledger, wherever the login user's home is.
	if strings.Contains(path, "/.local/state/machinarchy/") {
		return true
	}
	// Units, drop-ins and enablement links of the agent and the executor.
	segments := strings.Split(path, "/")
	systemd := false
	for _, segment := range segments {
		if systemd && strings.HasPrefix(segment, "machinarchy-") {
			return true
		}
		systemd = systemd || segment == "systemd"
	}
	return false
}

type file struct {
	options FileOptions
	path    string
	present bool
	content []byte
	owner   string
	group   string
	mode    uint32
	// secret is the reference content comes from, or nil.
	secret *configv1.SecretRef
}

func (f *file) SecretRef() (configv1.SecretRef, bool) {
	if f.secret == nil {
		return configv1.SecretRef{}, false
	}
	return *f.secret, true
}

func (f *file) UseSecret(value []byte) { f.content = value }

func newFile(options FileOptions, spec configv1.FileSpec) (*file, error) {
	f := &file{options: options, path: spec.Path, present: spec.State == nil || *spec.State == configv1.StatePresent}
	if !f.present {
		return f, nil
	}
	fallbackMode := configv1.DefaultMode
	if spec.ContentFrom != nil {
		f.secret, fallbackMode = &spec.ContentFrom.Secret, configv1.DefaultSecretMode
	} else {
		f.content = []byte(*spec.Content)
	}
	value := func(given *string, fallback string) string {
		if given != nil {
			return *given
		}
		return fallback
	}
	f.owner, f.group = value(spec.Owner, configv1.DefaultOwner), value(spec.Group, configv1.DefaultGroup)
	mode, err := strconv.ParseUint(value(spec.Mode, fallbackMode), 8, 32)
	if err != nil {
		return nil, failure(configv1.ClassInvalidSpec, "mode is not an octal number")
	}
	f.mode = uint32(mode)
	return f, nil
}

func (f *file) Key() string { return f.path }

// fileState is what was observed. Only metadata ever leaves the host.
type fileState struct {
	Exists bool   `json:"exists"`
	SHA256 string `json:"sha256,omitempty"`
	UID    uint32 `json:"uid"`
	GID    uint32 `json:"gid"`
	Mode   uint32 `json:"mode"`

	wantUID, wantGID     uint32
	ownerName, groupName string
}

func (s fileState) Properties() any { return s }

func (f *file) Observe(ctx context.Context) (Observation, error) {
	var state fileState
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.present {
		uid, gid, err := accountIDs(f.owner, f.group)
		if err != nil {
			return nil, err
		}
		state.wantUID, state.wantGID = uid, gid
	}
	missing, err := checkParents(f.options, f.path)
	if err != nil {
		return nil, err
	}
	if missing {
		if f.present {
			return nil, failure(configv1.ClassPreconditionFailed, "the parent directory is missing; it is never created")
		}
		return state, nil
	}
	info, err := os.Lstat(f.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return state, nil
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, failure(configv1.ClassPreconditionFailed, "the path is not a regular file")
	}
	// O_NOFOLLOW and O_NONBLOCK: the owner of the file cannot swap it, but root
	// may, and nothing here follows a link or blocks on a FIFO.
	handle, err := os.OpenFile(f.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = handle.Close() }()
	info, err = handle.Stat()
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() {
		return nil, failure(configv1.ClassPreconditionFailed, "the path is not a regular file")
	}
	sum := sha256.New()
	read, err := io.Copy(sum, io.LimitReader(contextReader{ctx, handle}, maxExistingBytes+1))
	if err != nil {
		return nil, err
	}
	if read > maxExistingBytes {
		return nil, failure(configv1.ClassPreconditionFailed, "the existing file is too large to manage")
	}
	state.Exists, state.SHA256 = true, hex.EncodeToString(sum.Sum(nil))
	state.UID, state.GID = stat.Uid, stat.Gid
	state.Mode = uint32(stat.Mode) & 0o7777
	state.ownerName, state.groupName = userName(stat.Uid), groupName(stat.Gid)
	return state, nil
}

// checkParents requires every directory from Base to the target's parent to be
// a real directory that only Owner can write, so that nobody else can redirect
// or replace the target. missing reports that one does not exist.
func checkParents(options FileOptions, target string) (missing bool, err error) {
	parent := filepath.Dir(target)
	relative, err := filepath.Rel(options.Base, parent)
	if err != nil || relative == ".." || strings.HasPrefix(relative, "../") {
		return false, failure(configv1.ClassNotAllowed, "no item may manage this path")
	}
	dirs := []string{options.Base}
	if relative != "." {
		current := options.Base
		for _, segment := range strings.Split(relative, "/") {
			current = filepath.Join(current, segment)
			dirs = append(dirs, current)
		}
	}
	for _, dir := range dirs {
		info, err := os.Lstat(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return true, nil
		case errors.Is(err, syscall.ENOTDIR):
			return false, failure(configv1.ClassPreconditionFailed, "a part of the path is not a directory")
		case err != nil:
			return false, err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		switch {
		case !info.IsDir():
			return false, failure(configv1.ClassPreconditionFailed, "a part of the path is a link or not a directory")
		case !ok || stat.Uid != options.Owner || info.Mode().Perm()&0o022 != 0:
			return false, failure(configv1.ClassPreconditionFailed, "a directory on the path can be written by a user other than root")
		}
	}
	return false, nil
}

func (f *file) Diff(observed Observation) []configv1.Change {
	state, ok := observed.(fileState)
	if !ok {
		return nil
	}
	if state.Exists != f.present {
		from, to := configv1.StateAbsent, configv1.StatePresent
		if !f.present {
			from, to = to, from
		}
		return []configv1.Change{{Property: "state", From: from, To: to}}
	}
	if !f.present {
		return nil
	}
	var changes []configv1.Change
	want := sha256.Sum256(f.content)
	if state.SHA256 != hex.EncodeToString(want[:]) {
		changes = append(changes, configv1.Change{Property: "content"})
	}
	if state.UID != state.wantUID {
		changes = append(changes, configv1.Change{Property: "owner", From: state.ownerName, To: f.owner})
	}
	if state.GID != state.wantGID {
		changes = append(changes, configv1.Change{Property: "group", From: state.groupName, To: f.group})
	}
	if state.Mode != f.mode {
		changes = append(changes, configv1.Change{Property: "mode", From: fmt.Sprintf("%04o", state.Mode), To: fmt.Sprintf("%04o", f.mode)})
	}
	return changes
}

// Apply replaces or removes the target. A replacement is a new file renamed
// over it, so a reader sees the old or the new content, and the metadata of an
// existing inode (which may have other hard links) is never changed.
func (f *file) Apply(ctx context.Context, observed Observation) (bool, error) {
	state, ok := observed.(fileState)
	if !ok {
		return false, failure(configv1.ClassInternal, "wrong observation")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	dir := filepath.Dir(f.path)
	if !f.present {
		// Unlink, not Remove: a directory is never removed.
		if err := syscall.Unlink(f.path); err != nil {
			return false, err
		}
		return true, syncDir(dir)
	}
	staged, err := os.CreateTemp(dir, ".machinarchy-*")
	if err != nil {
		return false, err
	}
	// Cleans up after a failure; a no-op after the rename.
	defer func() { _ = os.Remove(staged.Name()) }()
	_, err = staged.Write(f.content)
	if err == nil {
		// Owner before mode: until then only root can read it.
		err = staged.Chown(int(state.wantUID), int(state.wantGID))
	}
	if err == nil {
		err = errors.Join(staged.Chmod(os.FileMode(f.mode)), staged.Sync())
	}
	if err = errors.Join(err, staged.Close()); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := os.Rename(staged.Name(), f.path); err != nil {
		return false, err
	}
	return true, syncDir(dir)
}

func syncDir(path string) error {
	dir, err := os.Open(path) //nolint:gosec // G304: the checked parent of a target
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// accountIDs resolves names in the host's local account files: the release is
// built without cgo.
func accountIDs(owner, group string) (uid, gid uint32, err error) {
	unknown := failure(configv1.ClassPreconditionFailed, "unknown user or group")
	account, err := user.Lookup(owner)
	if err != nil {
		return 0, 0, unknown
	}
	members, err := user.LookupGroup(group)
	if err != nil {
		return 0, 0, unknown
	}
	userID, userErr := strconv.ParseUint(account.Uid, 10, 32)
	groupID, groupErr := strconv.ParseUint(members.Gid, 10, 32)
	if userErr != nil || groupErr != nil {
		return 0, 0, unknown
	}
	return uint32(userID), uint32(groupID), nil
}

func userName(uid uint32) string {
	id := strconv.FormatUint(uint64(uid), 10)
	if account, err := user.LookupId(id); err == nil {
		return account.Username
	}
	return id
}

func groupName(gid uint32) string {
	id := strconv.FormatUint(uint64(gid), 10)
	if group, err := user.LookupGroupId(id); err == nil {
		return group.Name
	}
	return id
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
