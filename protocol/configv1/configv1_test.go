package configv1

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// judge decodes and validates, as a consumer must.
func judge(data []byte) error {
	document, err := DecodeDocument(data)
	if err != nil {
		return err
	}
	return document.Validate()
}

func fixtures(t *testing.T, kind string) map[string][]byte {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", kind, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string][]byte{}
	for _, name := range paths {
		if filepath.Base(name) == "expected.json" {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		found[filepath.Base(name)] = data
	}
	if len(found) == 0 {
		t.Fatalf("no %s fixtures", kind)
	}
	return found
}

func TestValidFixtures(t *testing.T) {
	for name, data := range fixtures(t, "valid") {
		if err := judge(data); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestInvalidFixtures(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "invalid", "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected map[string]struct {
		Errors Errors `json:"errors"`
	}
	if err := json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	found := fixtures(t, "invalid")
	if len(found) != len(expected) {
		t.Fatalf("%d fixtures, %d expectations", len(found), len(expected))
	}
	for name, data := range found {
		var got Errors
		if !errors.As(judge(data), &got) {
			t.Errorf("%s: accepted", name)
			continue
		}
		if !reflect.DeepEqual(got, expected[name].Errors) {
			t.Errorf("%s: got %+v, want %+v", name, got, expected[name].Errors)
		}
	}
}

// valid builds a document of count file items.
func valid(count int) Document {
	document := Document{APIVersion: APIVersion}
	for range count {
		id := "item" + strings.Repeat("x", len(document.Items)%50) + "-" + string(rune('a'+len(document.Items)/50))
		document.Items = append(document.Items, Item{ID: id, Type: TypeFile, Spec: json.RawMessage(`{"path":"/etc/motd","content":"x"}`)})
	}
	return document
}

func codes(t *testing.T, err error) []Code {
	t.Helper()
	var refused Errors
	if !errors.As(err, &refused) {
		t.Fatalf("want Errors, got %v", err)
	}
	found := make([]Code, len(refused))
	for i, refusal := range refused {
		found[i] = refusal.Code
	}
	return found
}

func TestSizeAndCountBounds(t *testing.T) {
	encode := func(document Document) []byte {
		data, err := json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	full := valid(MaxItems)
	if err := judge(encode(full)); err != nil {
		t.Fatalf("%d items refused: %v", MaxItems, err)
	}
	over := valid(MaxItems + 1)
	_, err := DecodeDocument(encode(over))
	if got := codes(t, err); !reflect.DeepEqual(got, []Code{CodeTooManyItems}) {
		t.Errorf("decode: %v", got)
	}
	if got := codes(t, over.Validate()); !reflect.DeepEqual(got, []Code{CodeTooManyItems}) {
		t.Errorf("validate: %v", got)
	}

	data := encode(valid(1))
	atLimit := append(data, []byte(strings.Repeat(" ", MaxSubmittedBytes-len(data)))...)
	if err := judge(atLimit); err != nil {
		t.Errorf("text at the limit refused: %v", err)
	}
	if got := codes(t, judge(append(atLimit, ' '))); !reflect.DeepEqual(got, []Code{CodeTooLarge}) {
		t.Errorf("text over the limit: %v", got)
	}
	if got := codes(t, judge([]byte("{\"apiVersion\":\"\xff\"}"))); !reflect.DeepEqual(got, []Code{CodeInvalidDocument}) {
		t.Errorf("invalid UTF-8: %v", got)
	}
	nested := func(depth int) []byte {
		return []byte(strings.Repeat("[", depth) + strings.Repeat("]", depth))
	}
	if code := check(nested(MaxDepth), MaxDepth); code != "" {
		t.Errorf("depth %d: %s", MaxDepth, code)
	}
	if code := check(nested(MaxDepth+1), MaxDepth); code != CodeTooDeep {
		t.Errorf("depth %d: %q", MaxDepth+1, code)
	}

	content := strings.Repeat("a", MaxContentBytes)
	spec := FileSpec{Path: "/" + strings.Repeat("a", MaxPathBytes-1), Content: &content}
	if err := spec.Validate(); err != nil {
		t.Errorf("values at the limits refused: %v", err)
	}
}

func TestErrorsAreBoundedAndHoldNoValue(t *testing.T) {
	const canary = "CANARY-s3cr3t!"
	document := valid(MaxItems)
	for i := range document.Items {
		document.Items[i].Spec = json.RawMessage(`{"path":"` + canary + `","owner":"` + canary + `","mode":"` + canary + `","state":"` + canary + `","` + canary + `":1}`)
	}
	err := document.Validate()
	if got := codes(t, err); len(got) != MaxErrors {
		t.Errorf("%d errors, want %d", len(got), MaxErrors)
	}
	for _, data := range []string{
		`{"apiVersion":"` + canary + `"}`,
		`{"` + canary + `":"` + canary + `"}`,
		`{"apiVersion":"` + APIVersion + `","items":[{"id":"` + canary + `","type":"` + canary + `","spec":"` + canary + `"}]}`,
		`{"apiVersion":"` + APIVersion + `","items":[{"id":"a","type":"file","spec":{"path":"/a","contentFrom":{"secret":{"id":"` + canary + `","version":"` + canary + `"}}}}]}`,
		canary,
	} {
		err := judge([]byte(data))
		if err == nil || strings.Contains(err.Error(), "CANARY") {
			t.Errorf("%s: %v", data, err)
		}
	}
	if err != nil && strings.Contains(err.Error(), "CANARY") {
		t.Errorf("value echoed: %v", err)
	}
}

func TestValidateGoValues(t *testing.T) {
	text := func(value string) *string { return &value }
	for name, spec := range map[string]FileSpec{
		"invalid UTF-8 path":    {Path: "/etc/\xff", Content: text("x")},
		"invalid UTF-8 content": {Path: "/etc/motd", Content: text("\xff")},
		"empty secret":          {Path: "/etc/motd", ContentFrom: &ContentFrom{}},
	} {
		if spec.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := ParseFileSpec(json.RawMessage(`{"path":"/a","path":"/b","content":""}`)); err == nil {
		t.Error("duplicate key in a spec accepted")
	}
}

func TestTargetKey(t *testing.T) {
	item := Item{ID: "motd", Type: TypeFile, Spec: json.RawMessage(`{"path":"/etc/motd","state":"absent"}`)}
	namespace, key, err := TargetKey(item)
	if err != nil || namespace != NamespacePath || key != "/etc/motd" {
		t.Fatalf("got %q %q %v", namespace, key, err)
	}
	item.Spec = json.RawMessage(`{"path":"/etc//motd","state":"absent"}`)
	if _, _, err := TargetKey(item); err == nil {
		t.Error("second spelling of a path accepted")
	}
	directory := Item{ID: "motd-dir", Type: TypeDirectory, Spec: json.RawMessage(`{"path":"/etc/motd"}`)}
	if got, same, err := TargetKey(directory); err != nil || got != namespace || same != key {
		t.Fatalf("a directory does not conflict with a file: %q %q %v", got, same, err)
	}
	item.Type = "package"
	if _, _, err := TargetKey(item); err == nil {
		t.Error("unknown type accepted")
	}
}
