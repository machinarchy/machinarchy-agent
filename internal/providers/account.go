package providers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// User and group items (ADR-0013) read the local account files and change them
// with the shadow tools, by fixed path and argv, without a shell. Passwords are
// never read or set, and no home directory is created or removed.

const (
	accountDir = "/etc"
	useradd    = "/usr/sbin/useradd"
	usermod    = "/usr/sbin/usermod"
	userdel    = "/usr/sbin/userdel"
	groupadd   = "/usr/sbin/groupadd"
	groupdel   = "/usr/sbin/groupdel"
	// getent also asks the account sources the local files do not hold.
	getent         = "/usr/bin/getent"
	getentNotFound = 2
	// maxAccountFile bounds one account file.
	maxAccountFile = 4 << 20
	// firstUserID: a lower ID belongs to the system and is never removed.
	firstUserID = 1000
	// controllerGroup holds the SSH logins the controller uses.
	controllerGroup = "machinarchy-exec"
)

// accountEnv is the whole environment of an account tool.
var accountEnv = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}

// Accounts and groups no item may change, whatever the host allows (ADR-0013
// D7). UID 0, GID 0 and members of controllerGroup are protected as well.
var (
	protectedUsers  = []string{"root", "nobody", "machagent"}
	protectedGroups = []string{"root", "shadow", "disk", "machagent", controllerGroup}
	// noLogin are the shells accepted without being listed in /etc/shells.
	noLogin = []string{
		"/usr/sbin/nologin", "/sbin/nologin", "/usr/bin/nologin", "/bin/nologin", "/usr/bin/false", "/bin/false",
	}
)

// AccountOptions replaces how user and group items reach the host, for tests.
// The zero value is the real host.
type AccountOptions struct {
	// Dir holds passwd, group and shells.
	Dir string
	// Run runs a program. A change is given a context that never ends.
	Run func(ctx context.Context, path string, args ...string) (programResult, error)
	// Running reports whether any process has the user ID.
	Running func(uid int64) (bool, error)
}

func (o AccountOptions) withDefaults() AccountOptions {
	if o.Dir == "" {
		o.Dir = accountDir
	}
	if o.Run == nil {
		o.Run = func(ctx context.Context, path string, args ...string) (programResult, error) {
			return runProgramEnv(ctx, accountEnv, path, args...)
		}
	}
	if o.Running == nil {
		o.Running = running
	}
	return o
}

type userEntry struct {
	name                 string
	uid, gid             int64
	comment, home, shell string
}

type groupEntry struct {
	name    string
	gid     int64
	members []string
}

// accounts is the content of the local account files.
type accounts struct {
	users  []userEntry
	groups []groupEntry
}

func (a accounts) user(name string) (userEntry, bool) {
	i := slices.IndexFunc(a.users, func(u userEntry) bool { return u.name == name })
	if i < 0 {
		return userEntry{}, false
	}
	return a.users[i], true
}

func (a accounts) group(name string) (groupEntry, bool) {
	i := slices.IndexFunc(a.groups, func(g groupEntry) bool { return g.name == name })
	if i < 0 {
		return groupEntry{}, false
	}
	return a.groups[i], true
}

// groupName is the name of the first group with the ID, or the ID itself.
func (a accounts) groupName(gid int64) string {
	for _, g := range a.groups {
		if g.gid == gid {
			return g.name
		}
	}
	return strconv.FormatInt(gid, 10)
}

// supplementary lists, sorted, the groups that name the user as a member,
// without its primary group.
func (a accounts) supplementary(user, primary string) []string {
	var names []string
	for _, g := range a.groups {
		if g.name != primary && slices.Contains(g.members, user) {
			names = append(names, g.name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// protectedGroup also covers a second name of a protected group's ID.
func (a accounts) protectedGroup(name string) bool {
	if slices.Contains(protectedGroups, name) {
		return true
	}
	group, found := a.group(name)
	return found && (group.gid == 0 || slices.ContainsFunc(a.groups, func(other groupEntry) bool {
		return other.gid == group.gid && slices.Contains(protectedGroups, other.name)
	}))
}

// controllerLogin reports whether the user is a member of controllerGroup. A
// name listed there counts before the user exists.
func (a accounts) controllerLogin(name string) bool {
	group, found := a.group(controllerGroup)
	if !found {
		return false
	}
	user, exists := a.user(name)
	return slices.Contains(group.members, name) || (exists && user.gid == group.gid)
}

// load reads the local account files.
func (o AccountOptions) load() (accounts, error) {
	var a accounts
	passwd, err := o.lines("passwd")
	if err != nil {
		return a, err
	}
	groups, err := o.lines("group")
	if err != nil {
		return a, err
	}
	unreadable := failure(configv1.ClassIOError, "an account file holds a line that cannot be read")
	for _, line := range passwd {
		fields := strings.Split(line, ":")
		if len(fields) != 7 {
			return a, unreadable
		}
		uid, uidErr := strconv.ParseInt(fields[2], 10, 64)
		gid, gidErr := strconv.ParseInt(fields[3], 10, 64)
		if uidErr != nil || gidErr != nil {
			return a, unreadable
		}
		a.users = append(a.users, userEntry{name: fields[0], uid: uid, gid: gid, comment: fields[4], home: fields[5], shell: fields[6]})
	}
	for _, line := range groups {
		fields := strings.Split(line, ":")
		if len(fields) != 4 {
			return a, unreadable
		}
		gid, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return a, unreadable
		}
		var members []string
		if fields[3] != "" {
			members = strings.Split(fields[3], ",")
		}
		a.groups = append(a.groups, groupEntry{name: fields[0], gid: gid, members: members})
	}
	return a, nil
}

// lines returns the entries of an account file, without comments and the
// "+" and "-" lines of other sources.
func (o AccountOptions) lines(name string) ([]string, error) {
	file, err := os.Open(filepath.Join(o.Dir, name)) //nolint:gosec // G304: fixed names below the account directory
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxAccountFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxAccountFile {
		return nil, failure(configv1.ClassIOError, "an account file is too large")
	}
	var lines []string
	for line := range bytes.Lines(data) {
		text := strings.TrimRight(string(line), "\r\n")
		if text != "" && !strings.ContainsAny(text[:1], "#+-") {
			lines = append(lines, text)
		}
	}
	return lines, nil
}

// elsewhere refuses a name that another account source holds (ADR-0013 D10).
func (o AccountOptions) elsewhere(ctx context.Context, database, name string) error {
	result, err := o.Run(ctx, getent, database, "--", name)
	if stopped := ctx.Err(); stopped != nil {
		return stopped
	}
	switch {
	case err == nil && result.code == getentNotFound:
		return nil
	case err == nil && result.code == 0:
		return failure(configv1.ClassPreconditionFailed, "the name belongs to an account source that is not managed")
	}
	return failure(configv1.ClassIOError, "the account sources could not be asked")
}

// change runs one account tool. The last moment at which the item may still be
// stopped is before it starts (ADR-0013 D10).
func (o AccountOptions) change(ctx context.Context, path string, args ...string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	result, err := o.Run(context.WithoutCancel(ctx), path, args...)
	if err != nil {
		return true, failure(configv1.ClassIOError, "the account tool could not be run to its end")
	}
	if result.code != 0 {
		return true, failure(configv1.ClassPreconditionFailed, "the account tool refused the change")
	}
	return true, nil
}

// running reads the user IDs of every process.
func running(uid int64) (bool, error) {
	files, err := filepath.Glob("/proc/[0-9]*/status")
	if err != nil || len(files) == 0 {
		return false, errors.Join(err, failure(configv1.ClassIOError, "the processes could not be read"))
	}
	want := strconv.FormatInt(uid, 10)
	for _, name := range files {
		data, err := os.ReadFile(name) //nolint:gosec // G304: process status files
		if err != nil {
			// The process ended.
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
				continue
			}
			return false, err
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			if rest, found := strings.CutPrefix(line, "Uid:"); found && slices.Contains(strings.Fields(rest), want) {
				return true, nil
			}
		}
	}
	return false, nil
}
