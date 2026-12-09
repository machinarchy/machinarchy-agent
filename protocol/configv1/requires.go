package configv1

import (
	"encoding/json"
	"strconv"
)

// Dependencies between items (machinarchy ADR-084, agent ADR-0014).

// Bounds of the dependencies of one document or task.
const (
	// MaxRequires bounds the entries of one item's requires list.
	MaxRequires = 16
	// MaxEdges bounds the requires entries of one document or task.
	MaxEdges = 256
	// MaxBlockedBy bounds the blockedBy list of a skipped result.
	MaxBlockedBy = MaxRequires
)

// decodeRequires reads the requires field of one item. A list over MaxRequires
// is refused and not kept.
func decodeRequires(raw json.RawMessage, errs *Errors, itemID, pointer string) []string {
	entries, isArray := array(raw)
	switch {
	case !isArray:
		errs.add(itemID, pointer, CodeInvalidType)
		return nil
	case len(entries) > MaxRequires:
		errs.add(itemID, pointer, CodeTooManyDependencies)
		return nil
	}
	ids := make([]string, len(entries))
	for i, entry := range entries {
		var ok bool
		if ids[i], ok = text(entry); !ok {
			errs.add(itemID, pointer+"/"+strconv.Itoa(i), CodeInvalidType)
		}
	}
	return ids
}

// checkRequires applies the rules of ADR-084 §2 to the items of one document or
// task: bounds, existing targets, no self-reference, no duplicates and no
// cycle. ids[i] and requires[i] belong to the same item; an id that is not
// valid is skipped, because the caller has reported it. Errors carry item ids
// only, never values.
func checkRequires(ids []string, requires [][]string, errs *Errors) {
	index := map[string]int{}
	for i, id := range ids {
		if _, seen := index[id]; !seen && validItemID(id) {
			index[id] = i
		}
	}
	edges, refused := 0, false
	for i, list := range requires {
		pointer := itemPointer(i) + "/requires"
		id := shownID(ids[i])
		if len(list) > MaxRequires {
			errs.add(id, pointer, CodeTooManyDependencies)
			refused = true
			continue
		}
		edges += len(list)
		seen := map[string]bool{}
		for j, target := range list {
			field := pointer + "/" + strconv.Itoa(j)
			switch {
			case seen[target]:
				errs.add(id, field, CodeDuplicateID)
				refused = true
			case target == ids[i] && validItemID(target):
				errs.add(id, field, CodeInvalidValue)
				refused = true
			default:
				if _, known := index[target]; !known {
					errs.add(id, field, CodeInvalidValue)
					refused = true
				}
			}
			seen[target] = true
		}
	}
	if edges > MaxEdges {
		errs.add("", "/items", CodeTooManyDependencies)
		return
	}
	if refused {
		return
	}
	if _, cycle := Order(ids, requires); len(cycle) > 0 {
		for _, i := range cycle {
			errs.add(shownID(ids[i]), itemPointer(i)+"/requires", CodeDependencyCycle)
		}
	}
}

// Order returns the indexes of the items in the order they run: topological,
// and among the items that are ready the earliest in the document first, so
// items without requires keep their document order. Entries that name no item
// are ignored; the checks refuse them. If the items hold a cycle, order is nil
// and cycle holds the indexes of the items on one cycle, in the order of the
// dependencies.
func Order(ids []string, requires [][]string) (order, cycle []int) {
	index := map[string]int{}
	for i, id := range ids {
		if _, seen := index[id]; !seen {
			index[id] = i
		}
	}
	deps := make([][]int, len(ids))
	for i := range ids {
		if i >= len(requires) {
			break
		}
		for _, target := range requires[i] {
			if j, known := index[target]; known && j != i {
				deps[i] = append(deps[i], j)
			}
		}
	}
	done := make([]bool, len(ids))
	for len(order) < len(ids) {
		next := -1
		for i := range ids {
			if done[i] {
				continue
			}
			ready := true
			for _, j := range deps[i] {
				if !done[j] {
					ready = false
					break
				}
			}
			if ready {
				next = i
				break
			}
		}
		if next < 0 {
			return nil, findCycle(deps, done)
		}
		done[next] = true
		order = append(order, next)
	}
	return order, nil
}

// findCycle follows unfinished dependencies from the first unfinished item
// until one repeats. Every unfinished item has an unfinished dependency.
func findCycle(deps [][]int, done []bool) []int {
	start := 0
	for done[start] {
		start++
	}
	position := map[int]int{}
	var path []int
	for current := start; ; {
		if at, seen := position[current]; seen {
			return path[at:]
		}
		position[current] = len(path)
		path = append(path, current)
		for _, j := range deps[current] {
			if !done[j] {
				current = j
				break
			}
		}
	}
}
