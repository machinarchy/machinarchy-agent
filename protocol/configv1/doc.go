// Package configv1 is the machinarchy.io/config/v1 configuration document and
// its item types, shared by the controller and the executor so that both
// validate the same shape. It depends only on the Go standard library and runs
// nothing on a host.
//
// Use [DecodeDocument] on submitted JSON, then [Document.Validate]: decoding
// checks the structure of the document, validation checks its items. Both
// report [Errors], which name an item and a field but never carry a submitted
// value.
//
// [DecodeTaskInput] and [TaskOutput] are the input and result of the tasks
// config.observe and config.apply.
//
// Left to the caller: YAML parsing, the canonical form with its
// [MaxCanonicalBytes] bound, and conflicts between items with the same
// [TargetKey].
package configv1
