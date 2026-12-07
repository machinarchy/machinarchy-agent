package configv1

import _ "embed"

// The JSON Schemas (draft 2020-12) describe the same shape for editors and
// other tools. They cannot express every rule: duplicate keys and item ids,
// limits counted in bytes, nesting and text size, and integer spelling are
// checked by the Go functions only, which are the authority.

//go:embed schema/config-v1.schema.json
var documentSchema []byte

//go:embed schema/file.schema.json
var fileSchema []byte

// Identifiers of the schemas; the document schema refers to the file schema.
const (
	DocumentSchemaID = "https://machinarchy.io/schemas/config/v1/config-v1.schema.json"
	FileSchemaID     = "https://machinarchy.io/schemas/config/v1/file.schema.json"
)

// DocumentSchema returns the schema of a document.
func DocumentSchema() []byte { return append([]byte(nil), documentSchema...) }

// FileSchema returns the schema of a file item spec.
func FileSchema() []byte { return append([]byte(nil), fileSchema...) }
