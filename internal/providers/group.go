package providers

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// GroupType is the provider of group items (ADR-0013). Members are managed by
// user items only.
func GroupType(options AccountOptions) Type {
	options = options.withDefaults()
	return func(raw json.RawMessage) (Resource, error) {
		spec, err := configv1.ParseGroupSpec(raw)
		if err != nil {
			return nil, specFailure(err)
		}
		return &groupItem{options: options, spec: spec}, nil
	}
}

type groupItem struct {
	options AccountOptions
	spec    configv1.GroupSpec
}

type groupObservation struct {
	exists bool
	gid    int64
}

// Properties covers whether the group exists and its ID.
func (o groupObservation) Properties() any {
	if !o.exists {
		return map[string]any{"exists": false}
	}
	return map[string]any{"exists": true, "gid": o.gid}
}

func (g *groupItem) Key() string { return g.spec.Name }

func (g *groupItem) absent() bool {
	return g.spec.State != nil && *g.spec.State == configv1.StateAbsent
}

func (g *groupItem) Observe(ctx context.Context) (Observation, error) {
	all, err := g.options.load()
	if err != nil {
		return nil, err
	}
	group, exists := all.group(g.spec.Name)
	if !exists {
		if err := g.options.elsewhere(ctx, "group", g.spec.Name); err != nil {
			return nil, err
		}
	}
	observed := groupObservation{exists: exists, gid: group.gid}
	if !g.absent() && exists && g.spec.GID != nil && *g.spec.GID != group.gid {
		return nil, failure(configv1.ClassPreconditionFailed, "the group has another gid, which is set only at creation")
	}
	if len(g.Diff(observed)) == 0 {
		return observed, nil
	}
	if slices.Contains(protectedGroups, g.spec.Name) || (exists && all.protectedGroup(g.spec.Name)) {
		return nil, failure(configv1.ClassNotAllowed, "no item may change this group")
	}
	if !g.absent() {
		return observed, nil
	}
	if group.gid < firstUserID {
		return nil, failure(configv1.ClassNotAllowed, "no item may remove a system group")
	}
	if len(group.members) > 0 || slices.ContainsFunc(all.users, func(u userEntry) bool { return u.gid == group.gid }) {
		return nil, failure(configv1.ClassPreconditionFailed, "the group still has users")
	}
	return observed, nil
}

func (g *groupItem) Diff(observed Observation) []configv1.Change {
	o, ok := observed.(groupObservation)
	if !ok || o.exists != g.absent() {
		return nil
	}
	if g.absent() {
		return []configv1.Change{{Property: "state", From: configv1.StatePresent, To: configv1.StateAbsent}}
	}
	return []configv1.Change{{Property: "state", From: configv1.StateAbsent, To: configv1.StatePresent}}
}

func (g *groupItem) Apply(ctx context.Context, _ Observation) (bool, error) {
	if g.absent() {
		return g.options.change(ctx, groupdel, "--", g.spec.Name)
	}
	var args []string
	if g.spec.GID != nil {
		args = append(args, "-g", strconv.FormatInt(*g.spec.GID, 10))
	}
	if g.spec.System != nil && *g.spec.System {
		args = append(args, "-r")
	}
	return g.options.change(ctx, groupadd, append(args, "--", g.spec.Name)...)
}
