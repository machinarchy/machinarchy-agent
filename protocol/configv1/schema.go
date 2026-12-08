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

//go:embed schema/directory.schema.json
var directorySchema []byte

//go:embed schema/package.schema.json
var packageSchema []byte

//go:embed schema/service.schema.json
var serviceSchema []byte

//go:embed schema/user.schema.json
var userSchema []byte

//go:embed schema/group.schema.json
var groupSchema []byte

// Identifiers of the schemas; the document schema refers to the item schemas.
const (
	DocumentSchemaID  = "https://machinarchy.io/schemas/config/v1/config-v1.schema.json"
	FileSchemaID      = "https://machinarchy.io/schemas/config/v1/file.schema.json"
	DirectorySchemaID = "https://machinarchy.io/schemas/config/v1/directory.schema.json"
	PackageSchemaID   = "https://machinarchy.io/schemas/config/v1/package.schema.json"
	ServiceSchemaID   = "https://machinarchy.io/schemas/config/v1/service.schema.json"
	UserSchemaID      = "https://machinarchy.io/schemas/config/v1/user.schema.json"
	GroupSchemaID     = "https://machinarchy.io/schemas/config/v1/group.schema.json"
)

// DocumentSchema returns the schema of a document.
func DocumentSchema() []byte { return append([]byte(nil), documentSchema...) }

// FileSchema returns the schema of a file item spec.
func FileSchema() []byte { return append([]byte(nil), fileSchema...) }

// DirectorySchema returns the schema of a directory item spec.
func DirectorySchema() []byte { return append([]byte(nil), directorySchema...) }

// PackageSchema returns the schema of a package item spec.
func PackageSchema() []byte { return append([]byte(nil), packageSchema...) }

// ServiceSchema returns the schema of a service item spec.
func ServiceSchema() []byte { return append([]byte(nil), serviceSchema...) }

// UserSchema returns the schema of a user item spec.
func UserSchema() []byte { return append([]byte(nil), userSchema...) }

// GroupSchema returns the schema of a group item spec.
func GroupSchema() []byte { return append([]byte(nil), groupSchema...) }
