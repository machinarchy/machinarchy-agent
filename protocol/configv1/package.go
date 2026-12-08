package configv1

import (
	"encoding/json"
	"regexp"
	"slices"
)

// MaxPackageNameBytes bounds a package name.
const MaxPackageNameBytes = 128

// A name has one spelling and cannot be read as an option, path, glob,
// version or architecture. A final "-" means "remove" to apt (ADR-0011 D1).
var packageNamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9+._-]*[A-Za-z0-9+._])?$`)

// ValidPackageName reports whether name may be the name of a package item.
func ValidPackageName(name string) bool {
	return len(name) <= MaxPackageNameBytes && packageNamePattern.MatchString(name)
}

// ParsePackageSpec decodes and validates the spec of a package item. The
// error is an Errors with fields relative to the spec.
func ParsePackageSpec(raw json.RawMessage) (PackageSpec, error) {
	spec, errs := parsePackageSpec(raw)
	if len(errs) > 0 {
		return PackageSpec{}, errs
	}
	return spec, nil
}

func parsePackageSpec(raw json.RawMessage) (PackageSpec, Errors) {
	var spec PackageSpec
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
	unknown(fields, &errs, "", "", "name", "state")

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
	if value := str("name"); value != nil {
		spec.Name = *value
	}
	spec.State = str("state")

	for _, refusal := range spec.check() {
		if !slices.Contains(mistyped, refusal.Field) {
			errs.add("", refusal.Field, refusal.Code)
		}
	}
	return spec, errs
}

// Validate checks the values of a package spec. The error is an Errors, or
// nil.
func (s *PackageSpec) Validate() error { return s.check().result() }

func (s *PackageSpec) check() Errors {
	var errs Errors
	switch {
	case s.Name == "":
		errs.add("", "/name", CodeRequired)
	case !ValidPackageName(s.Name):
		errs.add("", "/name", CodeInvalidValue)
	}
	if s.State != nil && *s.State != StatePresent && *s.State != StateAbsent {
		errs.add("", "/state", CodeInvalidValue)
	}
	return errs
}
