package providers

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// membershipUser is a Resource that changes group memberships. useGrants is
// called, before Observe, with whether the host allows a group to be given or
// taken (ADR-0013 D8).
type membershipUser interface {
	useGrants(allowed func(group string) bool)
}

// UserType is the provider of user items (ADR-0013).
func UserType(options AccountOptions) Type {
	options = options.withDefaults()
	return func(raw json.RawMessage) (Resource, error) {
		spec, err := configv1.ParseUserSpec(raw)
		if err != nil {
			return nil, specFailure(err)
		}
		return &userItem{options: options, spec: spec, grants: func(string) bool { return false }}, nil
	}
}

type userItem struct {
	options AccountOptions
	spec    configv1.UserSpec
	grants  func(string) bool
}

func (u *userItem) useGrants(allowed func(string) bool) {
	if allowed != nil {
		u.grants = allowed
	}
}

type userObservation struct {
	exists bool
	user   userEntry
	group  string
	groups []string
	// wanted is what the item managed when the account was read.
	wanted configv1.UserSpec
}

// Properties covers the account's identity and the managed properties.
func (o userObservation) Properties() any {
	properties := map[string]any{"exists": o.exists}
	if !o.exists {
		return properties
	}
	properties["uid"] = o.user.uid
	if o.wanted.Group != nil {
		properties["group"] = o.group
	}
	if o.wanted.Groups != nil {
		properties["groups"] = o.groups
	}
	if o.wanted.Home != nil {
		properties["home"] = o.user.home
	}
	if o.wanted.Shell != nil {
		properties["shell"] = o.user.shell
	}
	if o.wanted.Comment != nil {
		properties["comment"] = o.user.comment
	}
	return properties
}

func (u *userItem) Key() string { return u.spec.Name }

func (u *userItem) absent() bool { return u.spec.State != nil && *u.spec.State == configv1.StateAbsent }

// Observe also checks that a needed change is one the item may make, so that a
// plan reports what an apply would refuse.
func (u *userItem) Observe(ctx context.Context) (Observation, error) {
	all, err := u.options.load()
	if err != nil {
		return nil, err
	}
	observed := userObservation{wanted: u.spec}
	if observed.user, observed.exists = all.user(u.spec.Name); observed.exists {
		observed.group = all.groupName(observed.user.gid)
		observed.groups = all.supplementary(u.spec.Name, observed.group)
	} else if err := u.options.elsewhere(ctx, "passwd", u.spec.Name); err != nil {
		return nil, err
	}
	if u.absent() {
		if !observed.exists {
			return observed, nil
		}
		return observed, u.checkRemoval(all, observed)
	}
	if observed.exists {
		if u.spec.UID != nil && *u.spec.UID != observed.user.uid {
			return nil, failure(configv1.ClassPreconditionFailed, "the account has another uid, which is set only at creation")
		}
		if u.spec.Home != nil && *u.spec.Home != observed.user.home {
			return nil, failure(configv1.ClassPreconditionFailed, "the account has another home, which is set only at creation")
		}
	}
	if len(u.Diff(observed)) == 0 {
		return observed, nil
	}
	return observed, u.checkPresent(ctx, all, observed)
}

var (
	errProtectedUser  = failure(configv1.ClassNotAllowed, "no item may change this account")
	errProtectedGroup = failure(configv1.ClassNotAllowed, "no item may give or take this group")
)

func protectedAccount(all accounts, name string, observed userObservation) bool {
	return slices.Contains(protectedUsers, name) || (observed.exists && observed.user.uid == 0) || all.controllerLogin(name)
}

// checkMemberships refuses a group the item may not give or take.
func (u *userItem) checkMemberships(all accounts, groups []string) error {
	for _, group := range groups {
		if all.protectedGroup(group) {
			return errProtectedGroup
		}
		if !u.grants(group) {
			return failure(configv1.ClassNotAllowed, "this host does not allow a group the item would give or take")
		}
	}
	return nil
}

func (u *userItem) checkRemoval(all accounts, observed userObservation) error {
	if protectedAccount(all, u.spec.Name, observed) || observed.user.uid < firstUserID {
		return errProtectedUser
	}
	if all.protectedGroup(observed.group) {
		return errProtectedGroup
	}
	if err := u.checkMemberships(all, observed.groups); err != nil {
		return err
	}
	busy, err := u.options.Running(observed.user.uid)
	if err != nil {
		return err
	}
	if busy {
		return failure(configv1.ClassPreconditionFailed, "the user has running processes")
	}
	return nil
}

// checkPresent judges a creation or a change.
func (u *userItem) checkPresent(ctx context.Context, all accounts, observed userObservation) error {
	if protectedAccount(all, u.spec.Name, observed) {
		return errProtectedUser
	}
	var wanted []string
	if u.spec.Groups != nil {
		wanted = *u.spec.Groups
	}
	if u.spec.Group != nil {
		wanted = append([]string{*u.spec.Group}, wanted...)
	}
	for _, group := range wanted {
		if _, found := all.group(group); !found {
			return failure(configv1.ClassPreconditionFailed, "a group the item names does not exist")
		}
	}
	// What is given or taken: the whole list for a new account, otherwise the
	// differences.
	changed := wanted
	if observed.exists {
		changed = nil
		if u.spec.Group != nil && *u.spec.Group != observed.group {
			changed = append(changed, observed.group, *u.spec.Group)
		}
		if u.spec.Groups != nil {
			for _, group := range *u.spec.Groups {
				if group != observed.group && !slices.Contains(observed.groups, group) {
					changed = append(changed, group)
				}
			}
			for _, group := range observed.groups {
				if !slices.Contains(*u.spec.Groups, group) {
					changed = append(changed, group)
				}
			}
		}
	}
	if err := u.checkMemberships(all, changed); err != nil {
		return err
	}
	if !observed.exists && u.spec.Group == nil {
		// useradd -U makes a group with the user's name.
		if _, found := all.group(u.spec.Name); found {
			return failure(configv1.ClassPreconditionFailed, "a group with the user's name exists; name it as the primary group")
		}
		if err := u.options.elsewhere(ctx, "group", u.spec.Name); err != nil {
			return err
		}
	}
	if u.spec.Shell != nil && (!observed.exists || *u.spec.Shell != observed.user.shell) {
		return u.checkShell(*u.spec.Shell)
	}
	return nil
}

func (u *userItem) checkShell(shell string) error {
	if slices.Contains(noLogin, shell) {
		return nil
	}
	listed, err := u.options.lines("shells")
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if !slices.Contains(listed, shell) {
		return failure(configv1.ClassPreconditionFailed, "the shell is not listed in /etc/shells")
	}
	return nil
}

// sortedGroups is the wanted list as it compares with an observation.
func sortedGroups(groups []string, primary string) string {
	sorted := slices.DeleteFunc(slices.Clone(groups), func(group string) bool { return group == primary })
	slices.Sort(sorted)
	return strings.Join(sorted, ",")
}

func (u *userItem) Diff(observed Observation) []configv1.Change {
	o, ok := observed.(userObservation)
	if !ok {
		return nil
	}
	if u.absent() {
		if !o.exists {
			return nil
		}
		return []configv1.Change{{Property: "state", From: configv1.StatePresent, To: configv1.StateAbsent}}
	}
	var changes []configv1.Change
	compare := func(property string, want *string, have string) {
		if want != nil && (!o.exists || *want != have) {
			changes = append(changes, configv1.Change{Property: property, From: have, To: *want})
		}
	}
	if !o.exists {
		changes = append(changes, configv1.Change{Property: "state", From: configv1.StateAbsent, To: configv1.StatePresent})
	}
	compare("group", u.spec.Group, o.group)
	if u.spec.Groups != nil {
		have, want := strings.Join(o.groups, ","), sortedGroups(*u.spec.Groups, o.group)
		if have != want {
			changes = append(changes, configv1.Change{Property: "groups", From: have, To: want})
		}
	}
	compare("shell", u.spec.Shell, o.user.shell)
	compare("comment", u.spec.Comment, o.user.comment)
	return changes
}

// Apply runs the one tool that makes the change.
func (u *userItem) Apply(ctx context.Context, observed Observation) (bool, error) {
	o, ok := observed.(userObservation)
	if !ok {
		return false, failure(configv1.ClassInternal, "no observation")
	}
	if u.absent() {
		return u.options.change(ctx, userdel, "--", u.spec.Name)
	}
	path, args := useradd, u.createArgs()
	if o.exists {
		path, args = usermod, u.changeArgs(o)
	}
	return u.options.change(ctx, path, append(args, "--", u.spec.Name)...)
}

func (u *userItem) createArgs() []string {
	args := []string{"-M"}
	if u.spec.UID != nil {
		args = append(args, "-u", strconv.FormatInt(*u.spec.UID, 10))
	}
	if u.spec.System != nil && *u.spec.System {
		args = append(args, "-r")
	}
	if u.spec.Group != nil {
		args = append(args, "-g", *u.spec.Group)
	} else {
		args = append(args, "-U")
	}
	if u.spec.Groups != nil && len(*u.spec.Groups) > 0 {
		args = append(args, "-G", strings.Join(*u.spec.Groups, ","))
	}
	for _, option := range []struct {
		flag  string
		value *string
	}{{"-d", u.spec.Home}, {"-s", u.spec.Shell}, {"-c", u.spec.Comment}} {
		if option.value != nil {
			args = append(args, option.flag, *option.value)
		}
	}
	return args
}

func (u *userItem) changeArgs(o userObservation) []string {
	var args []string
	primary := o.group
	if u.spec.Group != nil && *u.spec.Group != o.group {
		primary = *u.spec.Group
		args = append(args, "-g", primary)
	}
	if u.spec.Groups != nil && sortedGroups(*u.spec.Groups, o.group) != strings.Join(o.groups, ",") {
		args = append(args, "-G", sortedGroups(*u.spec.Groups, primary))
	}
	if u.spec.Shell != nil && *u.spec.Shell != o.user.shell {
		args = append(args, "-s", *u.spec.Shell)
	}
	if u.spec.Comment != nil && *u.spec.Comment != o.user.comment {
		args = append(args, "-c", *u.spec.Comment)
	}
	return args
}
