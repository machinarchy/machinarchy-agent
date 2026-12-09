package configv1

import (
	"regexp"
	"strconv"
	"strings"
)

// Code says why a field was refused.
type Code string

// The codes of a FieldError.
const (
	// CodeInvalidDocument is text that is not exactly one UTF-8 JSON value.
	CodeInvalidDocument Code = "invalid_document"
	CodeDuplicateKey    Code = "duplicate_key"
	CodeTooLarge        Code = "too_large"
	CodeTooDeep         Code = "too_deep"
	CodeTooManyItems    Code = "too_many_items"
	// CodeUnsupportedItem is an apiVersion, item type or field this version
	// does not know. It is never ignored.
	CodeUnsupportedItem Code = "unsupported_item"
	CodeRequired        Code = "required"
	CodeInvalidType     Code = "invalid_type"
	CodeInvalidValue    Code = "invalid_value"
	// CodeFieldNotAllowed is a known field that this item may not set.
	CodeFieldNotAllowed Code = "field_not_allowed"
	CodeDuplicateID     Code = "duplicate_id"
	// CodeTooManyDependencies is a requires list or a document over its bound.
	CodeTooManyDependencies Code = "too_many_dependencies"
	// CodeDependencyCycle marks an item on a cycle of requires.
	CodeDependencyCycle Code = "dependency_cycle"
)

// FieldError is one refusal. Field is a JSON pointer; ItemID is empty outside
// an item or when the item's id is itself invalid.
type FieldError struct {
	ItemID string `json:"itemId,omitempty"`
	Field  string `json:"field"`
	Code   Code   `json:"code"`
}

// Errors are the refusals of one document or spec, at most MaxErrors.
type Errors []FieldError

// Error lists the refusals. It holds no submitted value.
func (e Errors) Error() string {
	parts := make([]string, len(e))
	for i, refusal := range e {
		parts[i] = strconv.Quote(refusal.Field) + " " + string(refusal.Code)
		if refusal.ItemID != "" {
			parts[i] += " (item " + refusal.ItemID + ")"
		}
	}
	return "invalid configuration: " + strings.Join(parts, "; ")
}

func (e *Errors) add(itemID, field string, code Code) {
	if len(*e) < MaxErrors {
		*e = append(*e, FieldError{ItemID: itemID, Field: field, Code: code})
	}
}

// result avoids returning a non-nil error that holds no refusal.
func (e Errors) result() error {
	if len(e) == 0 {
		return nil
	}
	return e
}

// safeName is the shape of a submitted field name that may appear in an error.
var safeName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,31}$`)

// child points at a field of parent. An oddly shaped name could be anything,
// so the error then points at parent only.
func child(parent, name string) string {
	if !safeName.MatchString(name) {
		return parent
	}
	return parent + "/" + name
}
