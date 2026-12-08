package configv1

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
)

// MaxServiceNameBytes bounds a service unit name.
const MaxServiceNameBytes = 255

// An exact .service unit name by the rules of agentv1.ValidateServiceName. A
// template (name@.service) is not a unit that can run (ADR-0012 D1).
var serviceNamePattern = regexp.MustCompile(`^[A-Za-z0-9_@][A-Za-z0-9_@.-]*\.service$`)

var dotDotOrTemplate = regexp.MustCompile(`\.\.|@\.service$|^@`)

// ValidServiceName reports whether name may be the name of a service item.
func ValidServiceName(name string) bool {
	return len(name) <= MaxServiceNameBytes && serviceNamePattern.MatchString(name) && !dotDotOrTemplate.MatchString(name)
}

// ParseServiceSpec decodes and validates the spec of a service item. The
// error is an Errors with fields relative to the spec.
func ParseServiceSpec(raw json.RawMessage) (ServiceSpec, error) {
	spec, errs := parseServiceSpec(raw)
	if len(errs) > 0 {
		return ServiceSpec{}, errs
	}
	return spec, nil
}

func parseServiceSpec(raw json.RawMessage) (ServiceSpec, Errors) {
	var spec ServiceSpec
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
	unknown(fields, &errs, "", "", "name", "state", "enabled")

	// mistyped fields are reported once, not again by the value rules.
	var mistyped []string
	wrong := func(name string) {
		errs.add("", "/"+name, CodeInvalidType)
		mistyped = append(mistyped, "/"+name)
	}
	str := func(name string) *string {
		raw, present := fields[name]
		if !present {
			return nil
		}
		value, ok := text(raw)
		if !ok {
			wrong(name)
			return nil
		}
		return &value
	}
	if value := str("name"); value != nil {
		spec.Name = *value
	}
	spec.State = str("state")
	if raw, present := fields["enabled"]; present {
		switch string(bytes.TrimSpace(raw)) {
		case "true", "false":
			enabled := string(bytes.TrimSpace(raw)) == "true"
			spec.Enabled = &enabled
		default:
			wrong("enabled")
		}
	}

	for _, refusal := range spec.check() {
		// A mistyped state or enabled was still given.
		missingBoth := refusal.Field == "/state" && refusal.Code == CodeRequired && slices.Contains(mistyped, "/enabled")
		if !slices.Contains(mistyped, refusal.Field) && !missingBoth {
			errs.add("", refusal.Field, refusal.Code)
		}
	}
	return spec, errs
}

// Validate checks the values of a service spec. The error is an Errors, or
// nil.
func (s *ServiceSpec) Validate() error { return s.check().result() }

func (s *ServiceSpec) check() Errors {
	var errs Errors
	switch {
	case s.Name == "":
		errs.add("", "/name", CodeRequired)
	case !ValidServiceName(s.Name):
		errs.add("", "/name", CodeInvalidValue)
	}
	switch {
	case s.State == nil:
		// An item that manages nothing would always be compliant.
		if s.Enabled == nil {
			errs.add("", "/state", CodeRequired)
		}
	case *s.State != StateRunning && *s.State != StateStopped:
		errs.add("", "/state", CodeInvalidValue)
	}
	return errs
}
