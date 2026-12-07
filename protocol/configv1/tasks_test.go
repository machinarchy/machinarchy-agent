package configv1

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

var testKey = base64.StdEncoding.EncodeToString(make([]byte, FingerprintKeyBytes))

func taskInput(items string) string {
	return fmt.Sprintf(`{"fingerprintKey":%q,"items":[%s]}`, testKey, items)
}

func TestDecodeTaskInput(t *testing.T) {
	item := `{"id":"motd","type":"file","spec":{"path":"/etc/motd"}}`
	planned := `{"id":"motd","type":"file","spec":{},"fingerprint":"sha256:` + strings.Repeat("a", 64) + `"}`
	if input, err := DecodeTaskInput([]byte(taskInput(item)), false); err != nil || len(input.Items) != 1 || len(input.FingerprintKey) != 32 {
		t.Fatalf("observe: %+v, %v", input, err)
	}
	if _, err := DecodeTaskInput([]byte(taskInput(planned)), true); err != nil {
		t.Fatalf("apply: %v", err)
	}
	// An unknown type is a per-item matter.
	if _, err := DecodeTaskInput([]byte(taskInput(`{"id":"a","type":"package","spec":{}}`)), false); err != nil {
		t.Fatalf("unknown type: %v", err)
	}
	for name, test := range map[string]struct {
		input string
		apply bool
	}{
		"not an object":       {input: `[]`},
		"unknown field":       {input: strings.Replace(taskInput(item), `"items"`, `"extra":1,"items"`, 1)},
		"duplicate key":       {input: strings.Replace(taskInput(item), `"items"`, `"items":[],"items"`, 1)},
		"no key":              {input: `{"items":[` + item + `]}`},
		"short key":           {input: strings.Replace(taskInput(item), testKey, "YWJj", 1)},
		"key is not text":     {input: strings.Replace(taskInput(item), `"`+testKey+`"`, `null`, 1)},
		"no items":            {input: taskInput("")},
		"too many items":      {input: taskInput(strings.Repeat(item+",", MaxItems) + item)},
		"repeated id":         {input: taskInput(item + "," + item)},
		"bad id":              {input: taskInput(`{"id":"A B","type":"file","spec":{}}`)},
		"bad type":            {input: taskInput(`{"id":"a","type":"No Type","spec":{}}`)},
		"spec not an object":  {input: taskInput(`{"id":"a","type":"file","spec":1}`)},
		"unknown item field":  {input: taskInput(`{"id":"a","type":"file","spec":{},"x":1}`)},
		"fingerprint observe": {input: taskInput(planned)},
		"fingerprint missing": {input: taskInput(item), apply: true},
		"fingerprint form":    {input: taskInput(strings.Replace(planned, "sha256:", "md5:", 1)), apply: true},
	} {
		if _, err := DecodeTaskInput([]byte(test.input), test.apply); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestBoundKeepsEveryResult(t *testing.T) {
	var output TaskOutput
	for i := range MaxItems {
		output.Items = append(output.Items, ItemResult{
			ID: fmt.Sprintf("item-%d", i), Type: TypeFile, Status: StatusFailed,
			Changes: []Change{{Property: "owner", From: strings.Repeat("a", 600), To: "root"}, {Property: "group", From: strings.Repeat("b", 600)}},
			Error:   &ItemError{Class: ClassIOError, Message: strings.Repeat("é", 400)},
		})
	}
	output.Bound()
	encoded, err := json.Marshal(output)
	if err != nil || len(encoded) > MaxResultBytes || len(output.Items) != MaxItems {
		t.Fatalf("size %d, items %d, %v", len(encoded), len(output.Items), err)
	}
	for _, item := range output.Items {
		if !item.Truncated || item.Status != StatusFailed || item.Error.Class != ClassIOError ||
			len(item.Error.Message) > MaxMessageBytes || len(item.Changes) > 1 {
			t.Fatalf("item = %+v", item)
		}
	}
}

func FuzzDecodeTaskInput(f *testing.F) {
	f.Add([]byte(taskInput(`{"id":"motd","type":"file","spec":{}}`)), false)
	f.Fuzz(func(t *testing.T, data []byte, apply bool) {
		input, err := DecodeTaskInput(data, apply)
		if err == nil && (len(input.Items) == 0 || len(input.Items) > MaxItems || len(input.FingerprintKey) != FingerprintKeyBytes) {
			t.Fatalf("accepted %+v", input)
		}
	})
}
