package configv1

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"reflect"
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

func TestDecodeTaskInputRequires(t *testing.T) {
	pkg := `{"id":"pkg","type":"package","spec":{}}`
	svc := func(requires string) string {
		return `{"id":"svc","type":"service","spec":{},"requires":` + requires + `}`
	}
	input, err := DecodeTaskInput([]byte(taskInput(svc(`["pkg"]`)+","+pkg)), false)
	if err != nil || len(input.Items[0].Requires) != 1 || input.Items[0].Requires[0] != "pkg" {
		t.Fatalf("valid: %+v, %v", input, err)
	}
	many := make([]string, MaxRequires+1)
	for i := range many {
		many[i] = `"pkg"`
	}
	for name, test := range map[string]string{
		"unknown target":    taskInput(svc(`["gone"]`) + "," + pkg),
		"self":              taskInput(svc(`["svc"]`)),
		"duplicate":         taskInput(svc(`["pkg","pkg"]`) + "," + pkg),
		"not an array":      taskInput(svc(`"pkg"`) + "," + pkg),
		"entry not text":    taskInput(svc(`[1]`) + "," + pkg),
		"too many":          taskInput(svc("["+strings.Join(many, ",")+"]") + "," + pkg),
		"cycle":             taskInput(svc(`["pkg"]`) + `,{"id":"pkg","type":"package","spec":{},"requires":["svc"]}`),
		"left-out item":     taskInput(svc(`["not-in-this-task"]`)),
		"null requires":     taskInput(svc(`null`) + "," + pkg),
		"invalid target id": taskInput(svc(`["A B"]`) + "," + pkg),
	} {
		if _, err := DecodeTaskInput([]byte(test), false); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestEdgeBound(t *testing.T) {
	// 17 items of 16 requires each exceed the 256 edges of a document.
	document := Document{APIVersion: APIVersion}
	for i := range 17 {
		item := Item{ID: "item-" + string(rune('a'+i)), Type: TypeFile, Spec: json.RawMessage(`{"path":"/etc/motd","content":"x"}`)}
		document.Items = append(document.Items, item)
	}
	for i := 1; i < len(document.Items); i++ {
		for j := range MaxRequires {
			if j < i {
				document.Items[i].Requires = append(document.Items[i].Requires, document.Items[j].ID)
			}
		}
	}
	if err := document.Validate(); err != nil {
		t.Fatalf("%d edges refused: %v", func() (n int) {
			for _, item := range document.Items {
				n += len(item.Requires)
			}
			return
		}(), err)
	}
	for i := range 17 {
		document.Items = append(document.Items, Item{ID: "more-" + string(rune('a'+i)), Type: TypeFile, Spec: json.RawMessage(`{"path":"/etc/motd","content":"x"}`),
			Requires: []string{"item-a"}})
	}
	for i := 17; i < len(document.Items); i++ {
		document.Items[i].Requires = append(document.Items[i].Requires, "item-b", "item-c", "item-d", "item-e", "item-f", "item-g", "item-h", "item-i",
			"item-j", "item-k", "item-l", "item-m", "item-n", "item-o", "item-p")
	}
	if got := codes(t, document.Validate()); got[0] != CodeTooManyDependencies {
		t.Fatalf("over the edge bound: %v", got)
	}
}

func TestOrder(t *testing.T) {
	ids := []string{"d", "c", "b", "a"}
	order, cycle := Order(ids, [][]string{{"c"}, {"b"}, {"a"}, nil})
	if cycle != nil || !reflect.DeepEqual(order, []int{3, 2, 1, 0}) {
		t.Fatalf("chain: %v %v", order, cycle)
	}
	// Without requires the document order stays.
	order, _ = Order(ids, nil)
	if !reflect.DeepEqual(order, []int{0, 1, 2, 3}) {
		t.Fatalf("no requires: %v", order)
	}
	// An independent item stays ahead of one that waits.
	order, _ = Order([]string{"w", "x", "y"}, [][]string{{"y"}, nil, nil})
	if !reflect.DeepEqual(order, []int{1, 2, 0}) {
		t.Fatalf("ready first: %v", order)
	}
	// A cycle behind an independent item is found, and only the cycle is named.
	order, cycle = Order([]string{"a", "b", "c", "d"}, [][]string{{"b"}, {"c"}, {"b"}, nil})
	if order != nil || !reflect.DeepEqual(cycle, []int{1, 2}) {
		t.Fatalf("cycle: %v %v", order, cycle)
	}
}

func TestDecodeCatalogInput(t *testing.T) {
	item := `{"id":"motd","type":"file","spec":{}}`
	if input, err := DecodeCatalogInput([]byte(taskInput(item))); err != nil || len(input.Items) != 1 {
		t.Fatalf("catalog: %+v, %v", input, err)
	}
	planned := `{"id":"motd","type":"file","spec":{},"fingerprint":"sha256:` + strings.Repeat("a", 64) + `"}`
	if _, err := DecodeCatalogInput([]byte(taskInput(planned))); err == nil {
		t.Fatal("a catalog item with a fingerprint was accepted")
	}
	if _, err := DecodeCatalogInput([]byte(`{"items":[` + item + `]}`)); err == nil {
		t.Fatal("a catalog without a fingerprint key was accepted")
	}
}
