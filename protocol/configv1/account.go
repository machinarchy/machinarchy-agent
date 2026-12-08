package configv1

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Bounds of user and group specs.
const (
	// MaxAccountID is the largest uid or gid a spec may ask for. 0 is never
	// accepted: no item creates a second root.
	MaxAccountID = math.MaxInt32
	// MaxGroups bounds the supplementary groups of a user.
	MaxGroups = 32
	// MaxCommentBytes bounds the comment of a user.
	MaxCommentBytes = 256
)

// ValidAccountName reports whether name may be the name of a user or a group
// (ADR-0013 D1).
func ValidAccountName(name string) bool { return accountPattern.MatchString(name) }

// ParseUserSpec decodes and validates the spec of a user item. The error is an
// Errors with fields relative to the spec.
func ParseUserSpec(raw json.RawMessage) (UserSpec, error) {
	spec, errs := parseUserSpec(raw)
	if len(errs) > 0 {
		return UserSpec{}, errs
	}
	return spec, nil
}

// ParseGroupSpec decodes and validates the spec of a group item. The error is
// an Errors with fields relative to the spec.
func ParseGroupSpec(raw json.RawMessage) (GroupSpec, error) {
	spec, errs := parseGroupSpec(raw)
	if len(errs) > 0 {
		return GroupSpec{}, errs
	}
	return spec, nil
}

// specReader reads the typed fields of one spec. A mistyped field is reported
// once, not again by the value rules.
type specReader struct {
	fields   map[string]json.RawMessage
	errs     Errors
	mistyped []string
}

func readSpec(raw json.RawMessage, known ...string) (*specReader, bool) {
	r := &specReader{}
	if code := check(raw, specDepth); code != "" {
		r.errs.add("", "", code)
		return r, false
	}
	var ok bool
	if r.fields, ok = object(raw); !ok {
		r.errs.add("", "", CodeInvalidType)
		return r, false
	}
	unknown(r.fields, &r.errs, "", "", known...)
	return r, true
}

func (r *specReader) wrong(field string) {
	r.errs.add("", field, CodeInvalidType)
	r.mistyped = append(r.mistyped, field)
}

func (r *specReader) text(name string) *string {
	raw, present := r.fields[name]
	if !present {
		return nil
	}
	value, ok := text(raw)
	if !ok {
		r.wrong("/" + name)
		return nil
	}
	return &value
}

func (r *specReader) boolean(name string) *bool {
	raw, present := r.fields[name]
	if !present {
		return nil
	}
	literal := string(bytes.TrimSpace(raw))
	if literal != "true" && literal != "false" {
		r.wrong("/" + name)
		return nil
	}
	value := literal == "true"
	return &value
}

func (r *specReader) number(name string) *int64 {
	raw, present := r.fields[name]
	if !present {
		return nil
	}
	value, ok := integer(raw)
	if !ok {
		r.wrong("/" + name)
		return nil
	}
	return &value
}

func (r *specReader) texts(name string) *[]string {
	raw, present := r.fields[name]
	if !present {
		return nil
	}
	elements, ok := array(raw)
	if !ok {
		r.wrong("/" + name)
		return nil
	}
	values := make([]string, 0, len(elements))
	for i, element := range elements {
		value, ok := text(element)
		if !ok {
			r.wrong("/" + name + "/" + strconv.Itoa(i))
			// The list as a whole is not judged any further.
			r.mistyped = append(r.mistyped, "/"+name)
			return nil
		}
		values = append(values, value)
	}
	return &values
}

// add keeps the value rules' refusals of fields that had the right type.
func (r *specReader) add(refusals Errors) {
	for _, refusal := range refusals {
		mistyped := slices.ContainsFunc(r.mistyped, func(field string) bool {
			return refusal.Field == field || strings.HasPrefix(refusal.Field, field+"/")
		})
		if !mistyped {
			r.errs.add("", refusal.Field, refusal.Code)
		}
	}
}

func parseUserSpec(raw json.RawMessage) (UserSpec, Errors) {
	var spec UserSpec
	r, ok := readSpec(raw, "name", "state", "uid", "system", "group", "groups", "home", "shell", "comment")
	if !ok {
		return spec, r.errs
	}
	if name := r.text("name"); name != nil {
		spec.Name = *name
	}
	spec.State = r.text("state")
	spec.UID = r.number("uid")
	spec.System = r.boolean("system")
	spec.Group = r.text("group")
	spec.Groups = r.texts("groups")
	spec.Home = r.text("home")
	spec.Shell = r.text("shell")
	spec.Comment = r.text("comment")
	r.add(spec.check())
	return spec, r.errs
}

func parseGroupSpec(raw json.RawMessage) (GroupSpec, Errors) {
	var spec GroupSpec
	r, ok := readSpec(raw, "name", "state", "gid", "system")
	if !ok {
		return spec, r.errs
	}
	if name := r.text("name"); name != nil {
		spec.Name = *name
	}
	spec.State = r.text("state")
	spec.GID = r.number("gid")
	spec.System = r.boolean("system")
	r.add(spec.check())
	return spec, r.errs
}

// Validate checks the values of a user spec. The error is an Errors, or nil.
func (s *UserSpec) Validate() error { return s.check().result() }

// Validate checks the values of a group spec. The error is an Errors, or nil.
func (s *GroupSpec) Validate() error { return s.check().result() }

func checkName(errs *Errors, name string) {
	switch {
	case name == "":
		errs.add("", "/name", CodeRequired)
	case !ValidAccountName(name):
		errs.add("", "/name", CodeInvalidValue)
	}
}

// presentOnly refuses, for an absent account, every field that was set.
func presentOnly(errs *Errors, state *string, set map[string]bool) bool {
	value := StatePresent
	if state != nil {
		value = *state
	}
	switch value {
	case StatePresent:
		return true
	case StateAbsent:
		for _, name := range []string{"uid", "gid", "system", "group", "groups", "home", "shell", "comment"} {
			if set[name] {
				errs.add("", "/"+name, CodeFieldNotAllowed)
			}
		}
	default:
		errs.add("", "/state", CodeInvalidValue)
	}
	return false
}

func validID(id *int64) bool { return id == nil || (*id >= 1 && *id <= MaxAccountID) }

// An account field is one line of a colon-separated file.
func validAccountPath(value string) bool { return validPath(value) && !strings.Contains(value, ":") }

func validComment(value string) bool {
	return len(value) <= MaxCommentBytes && utf8.ValidString(value) &&
		!strings.ContainsFunc(value, func(r rune) bool { return r == ':' || unicode.IsControl(r) })
}

func (s *UserSpec) check() Errors {
	var errs Errors
	checkName(&errs, s.Name)
	if !presentOnly(&errs, s.State, map[string]bool{
		"uid": s.UID != nil, "system": s.System != nil, "group": s.Group != nil, "groups": s.Groups != nil,
		"home": s.Home != nil, "shell": s.Shell != nil, "comment": s.Comment != nil,
	}) {
		return errs
	}
	if !validID(s.UID) {
		errs.add("", "/uid", CodeInvalidValue)
	}
	if s.Group != nil && !ValidAccountName(*s.Group) {
		errs.add("", "/group", CodeInvalidValue)
	}
	if s.Groups != nil {
		if len(*s.Groups) > MaxGroups {
			errs.add("", "/groups", CodeInvalidValue)
		} else {
			for i, group := range *s.Groups {
				// One spelling of a list: no name twice, and the primary
				// group is not also a supplementary one.
				if !ValidAccountName(group) || slices.Contains((*s.Groups)[:i], group) || (s.Group != nil && *s.Group == group) {
					errs.add("", "/groups/"+strconv.Itoa(i), CodeInvalidValue)
				}
			}
		}
	}
	if s.Home != nil && !validAccountPath(*s.Home) {
		errs.add("", "/home", CodeInvalidValue)
	}
	if s.Shell != nil && !validAccountPath(*s.Shell) {
		errs.add("", "/shell", CodeInvalidValue)
	}
	if s.Comment != nil && !validComment(*s.Comment) {
		errs.add("", "/comment", CodeInvalidValue)
	}
	return errs
}

func (s *GroupSpec) check() Errors {
	var errs Errors
	checkName(&errs, s.Name)
	if !presentOnly(&errs, s.State, map[string]bool{"gid": s.GID != nil, "system": s.System != nil}) {
		return errs
	}
	if !validID(s.GID) {
		errs.add("", "/gid", CodeInvalidValue)
	}
	return errs
}
