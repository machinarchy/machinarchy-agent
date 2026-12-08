package configv1

import (
	"encoding/json"
	"slices"
)

// ParseDirectorySpec decodes and validates the spec of a directory item. The
// error is an Errors with fields relative to the spec.
func ParseDirectorySpec(raw json.RawMessage) (DirectorySpec, error) {
	spec, errs := parseDirectorySpec(raw)
	if len(errs) > 0 {
		return DirectorySpec{}, errs
	}
	return spec, nil
}

func parseDirectorySpec(raw json.RawMessage) (DirectorySpec, Errors) {
	var spec DirectorySpec
	var errs Errors
	if code := check(raw, specDepth); code != "" {
		errs.add("", "", code)
		return spec, errs
	}
	fields, ok := object(raw)
	if !ok {
		errs.add("", "", CodeInvalidType)
		return spec, errs
	}
	unknown(fields, &errs, "", "", "path", "state", "owner", "group", "mode")

	// mistyped fields are reported once, not again by the value rules.
	var mistyped []string
	str := func(name string) *string {
		raw, present := fields[name]
		if !present {
			return nil
		}
		value, ok := text(raw)
		if !ok {
			errs.add("", "/"+name, CodeInvalidType)
			mistyped = append(mistyped, "/"+name)
			return nil
		}
		return &value
	}
	if value := str("path"); value != nil {
		spec.Path = *value
	}
	spec.State = str("state")
	spec.Owner = str("owner")
	spec.Group = str("group")
	spec.Mode = str("mode")

	for _, refusal := range spec.check() {
		if !slices.Contains(mistyped, refusal.Field) {
			errs.add("", refusal.Field, refusal.Code)
		}
	}
	return spec, errs
}

// Validate checks the values of a directory spec. The error is an Errors, or
// nil.
func (s *DirectorySpec) Validate() error { return s.check().result() }

func (s *DirectorySpec) check() Errors {
	var errs Errors
	switch {
	case s.Path == "":
		errs.add("", "/path", CodeRequired)
	case !validPath(s.Path):
		errs.add("", "/path", CodeInvalidValue)
	}
	state := StatePresent
	if s.State != nil {
		state = *s.State
	}
	switch state {
	case StatePresent:
		if s.Owner != nil && !accountPattern.MatchString(*s.Owner) {
			errs.add("", "/owner", CodeInvalidValue)
		}
		if s.Group != nil && !accountPattern.MatchString(*s.Group) {
			errs.add("", "/group", CodeInvalidValue)
		}
		if s.Mode != nil && !modePattern.MatchString(*s.Mode) {
			errs.add("", "/mode", CodeInvalidValue)
		}
	case StateAbsent:
		for _, field := range []struct {
			name string
			set  bool
		}{{"owner", s.Owner != nil}, {"group", s.Group != nil}, {"mode", s.Mode != nil}} {
			if field.set {
				errs.add("", "/"+field.name, CodeFieldNotAllowed)
			}
		}
	default:
		errs.add("", "/state", CodeInvalidValue)
	}
	return errs
}
