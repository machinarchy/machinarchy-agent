// Package schemacheck holds only tests: the published JSON Schemas of
// protocol/configv1 against its fixtures, with a validator the protocol module
// may not depend on.
package schemacheck

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const testdata = "../../protocol/configv1/testdata"

func compile(t *testing.T) *jsonschema.Schema {
	t.Helper()
	compiler := jsonschema.NewCompiler()
	for id, raw := range map[string][]byte{
		configv1.DocumentSchemaID:  configv1.DocumentSchema(),
		configv1.FileSchemaID:      configv1.FileSchema(),
		configv1.DirectorySchemaID: configv1.DirectorySchema(),
		configv1.PackageSchemaID:   configv1.PackageSchema(),
		configv1.ServiceSchemaID:   configv1.ServiceSchema(),
		configv1.UserSchemaID:      configv1.UserSchema(),
		configv1.GroupSchemaID:     configv1.GroupSchema(),
	} {
		document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if err := compiler.AddResource(id, document); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	schema, err := compiler.Compile(configv1.DocumentSchemaID)
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

// accepts reports whether the schema accepts the file. Text a JSON reader
// cannot take as one value counts as refused.
func accepts(t *testing.T, schema *jsonschema.Schema, name string) bool {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return false
	}
	return schema.Validate(value) == nil
}

func TestSchemasMatchFixtures(t *testing.T) {
	schema := compile(t)
	raw, err := os.ReadFile(filepath.Join(testdata, "invalid", "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected map[string]struct {
		SchemaAccepts bool `json:"schemaAccepts"`
	}
	if err := json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	valid, err := filepath.Glob(filepath.Join(testdata, "valid", "*.json"))
	if err != nil || len(valid) == 0 || len(expected) == 0 {
		t.Fatalf("fixtures missing: %v", err)
	}
	for _, name := range valid {
		if !accepts(t, schema, name) {
			t.Errorf("schema refuses %s", name)
		}
	}
	// schemaAccepts marks the rules a JSON Schema cannot express.
	for name, want := range expected {
		if got := accepts(t, schema, filepath.Join(testdata, "invalid", name)); got != want.SchemaAccepts {
			t.Errorf("%s: schema accepts = %v, want %v", name, got, want.SchemaAccepts)
		}
	}
}
