package configv1

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// specDepth is what remains of MaxDepth inside the document, the item list and
// the item.
const specDepth = MaxDepth - 3

var (
	accountPattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	modePattern    = regexp.MustCompile(`^0[0-7]{3}$`)
)

// ParseFileSpec decodes and validates the spec of a file item. The error is an
// Errors with fields relative to the spec.
func ParseFileSpec(raw json.RawMessage) (FileSpec, error) {
	spec, errs := parseFileSpec(raw)
	if len(errs) > 0 {
		return FileSpec{}, errs
	}
	return spec, nil
}

func parseFileSpec(raw json.RawMessage) (FileSpec, Errors) {
	var spec FileSpec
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
	unknown(fields, &errs, "", "", "path", "state", "content", "contentFrom", "owner", "group", "mode")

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
	spec.Content = str("content")
	spec.Owner = str("owner")
	spec.Group = str("group")
	spec.Mode = str("mode")
	if raw, present := fields["contentFrom"]; present {
		before := len(errs)
		spec.ContentFrom = parseContentFrom(raw, &errs)
		if len(errs) > before {
			mistyped = append(mistyped, "/content", "/contentFrom")
		}
	}

	for _, refusal := range spec.check() {
		if !slices.ContainsFunc(mistyped, func(field string) bool {
			return refusal.Field == field || strings.HasPrefix(refusal.Field, field+"/")
		}) {
			errs.add("", refusal.Field, refusal.Code)
		}
	}
	return spec, errs
}

func parseContentFrom(raw json.RawMessage, errs *Errors) *ContentFrom {
	// member returns one field of an object that has no other field.
	member := func(raw json.RawMessage, pointer string, names ...string) (map[string]json.RawMessage, bool) {
		fields, ok := object(raw)
		if !ok {
			errs.add("", pointer, CodeInvalidType)
			return nil, false
		}
		unknown(fields, errs, "", pointer, names...)
		for _, name := range names {
			if _, present := fields[name]; !present {
				errs.add("", pointer+"/"+name, CodeRequired)
				return nil, false
			}
		}
		return fields, true
	}
	outer, ok := member(raw, "/contentFrom", "secret")
	if !ok {
		return nil
	}
	inner, ok := member(outer["secret"], "/contentFrom/secret", "id", "version")
	if !ok {
		return nil
	}
	var from ContentFrom
	if from.Secret.ID, ok = text(inner["id"]); !ok {
		errs.add("", "/contentFrom/secret/id", CodeInvalidType)
	}
	if from.Secret.Version, ok = integer(inner["version"]); !ok {
		errs.add("", "/contentFrom/secret/version", CodeInvalidType)
	}
	return &from
}

// Validate checks the values of a file spec. The error is an Errors, or nil.
func (s *FileSpec) Validate() error { return s.check().result() }

func (s *FileSpec) check() Errors {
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
		s.checkPresent(&errs)
	case StateAbsent:
		for _, field := range []struct {
			name string
			set  bool
		}{
			{"content", s.Content != nil}, {"contentFrom", s.ContentFrom != nil},
			{"owner", s.Owner != nil}, {"group", s.Group != nil}, {"mode", s.Mode != nil},
		} {
			if field.set {
				errs.add("", "/"+field.name, CodeFieldNotAllowed)
			}
		}
	default:
		errs.add("", "/state", CodeInvalidValue)
	}
	return errs
}

func (s *FileSpec) checkPresent(errs *Errors) {
	switch {
	case s.Content == nil && s.ContentFrom == nil:
		errs.add("", "/content", CodeRequired)
	case s.Content != nil && s.ContentFrom != nil:
		errs.add("", "/contentFrom", CodeFieldNotAllowed)
	}
	if s.Content != nil {
		switch {
		case len(*s.Content) > MaxContentBytes:
			errs.add("", "/content", CodeTooLarge)
		case !utf8.ValidString(*s.Content), strings.ContainsRune(*s.Content, 0):
			errs.add("", "/content", CodeInvalidValue)
		}
	}
	if s.ContentFrom != nil {
		if !uuidPattern.MatchString(s.ContentFrom.Secret.ID) {
			errs.add("", "/contentFrom/secret/id", CodeInvalidValue)
		}
		if version := s.ContentFrom.Secret.Version; version < 1 || version > MaxSecretVersion {
			errs.add("", "/contentFrom/secret/version", CodeInvalidValue)
		}
	}
	if s.Owner != nil && !accountPattern.MatchString(*s.Owner) {
		errs.add("", "/owner", CodeInvalidValue)
	}
	if s.Group != nil && !accountPattern.MatchString(*s.Group) {
		errs.add("", "/group", CodeInvalidValue)
	}
	if s.Mode != nil {
		switch {
		case !modePattern.MatchString(*s.Mode):
			errs.add("", "/mode", CodeInvalidValue)
		// Secret content must not be readable by every user.
		case s.ContentFrom != nil && ((*s.Mode)[3]-'0')&4 != 0:
			errs.add("", "/mode", CodeInvalidValue)
		}
	}
}

// validPath accepts one spelling of an absolute path below the root, so that
// equal targets are equal bytes.
func validPath(value string) bool {
	return len(value) <= MaxPathBytes && utf8.ValidString(value) &&
		strings.HasPrefix(value, "/") && value != "/" && path.Clean(value) == value &&
		strings.IndexFunc(value, unicode.IsControl) < 0
}
