package rootexec

import "slices"

// peer is who connected.
type peer struct {
	uid, gid uint32
	groups   []uint32 // supplementary
}

// allowed: root, or a process that has the group.
func (p peer) allowed(group uint32) bool {
	return p.uid == 0 || p.gid == group || slices.Contains(p.groups, group)
}
