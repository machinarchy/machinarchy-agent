package configv1

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

const secretID = "0b6c2a8e-1f4d-4c3a-9a51-7d2e8f90ab12"

func TestSecretValuesMatchTheirBindingOnly(t *testing.T) {
	ref := SecretRef{ID: secretID, Version: 2}
	binding, err := BindSecret(ref, []byte("right"))
	if err != nil {
		t.Fatal(err)
	}
	again, err := BindSecret(ref, []byte("right"))
	if err != nil || bytes.Equal(binding.Salt, again.Salt) || binding.Digest == again.Digest {
		t.Fatalf("each binding needs its own salt: %v", err)
	}
	bindings := []SecretBinding{binding}
	for name, test := range map[string]struct {
		value SecretValue
		match bool
	}{
		"bound":         {SecretValue{ID: secretID, Version: 2, Value: []byte("right")}, true},
		"swapped value": {SecretValue{ID: secretID, Version: 2, Value: []byte("wrong")}, false},
		"other version": {SecretValue{ID: secretID, Version: 3, Value: []byte("right")}, false},
	} {
		message, err := EncodeSecretValues([]SecretValue{test.value})
		if err != nil {
			t.Fatal(err)
		}
		filtered, complete := FilterSecretValues(bindings, message)
		if complete != test.match || (filtered != nil) != test.match {
			t.Errorf("%s: filtered %t, complete %t", name, filtered != nil, complete)
		}
	}
}

func TestSecretValuesBounds(t *testing.T) {
	value := func(version int64, size int) SecretValue {
		return SecretValue{ID: secretID, Version: version, Value: bytes.Repeat([]byte("v"), size)}
	}
	for name, values := range map[string][]SecretValue{
		"empty value": {value(1, 0)},
		"too large":   {value(1, MaxSecretValueBytes+1)},
		"too much":    {value(1, MaxSecretValueBytes), value(2, MaxSecretValueBytes), value(3, 1)},
		"repeated":    {value(1, 1), value(1, 1)},
		"bad id":      {{ID: "x", Version: 1, Value: []byte("v")}},
	} {
		if _, err := EncodeSecretValues(values); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	largest, err := EncodeSecretValues([]SecretValue{value(1, MaxSecretValueBytes), value(2, MaxSecretValueBytes)})
	if err != nil || len(largest) > MaxSecretValuesMessage {
		t.Fatalf("largest message: %d bytes, %v", len(largest), err)
	}
	for name, data := range map[string]string{
		"unknown field": `{"values":[],"x":1}`, "trailing": `{"values":[]}{}`, "not json": `hunter2`,
	} {
		_, err := DecodeSecretValues([]byte(data))
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTaskInputSecretBindings(t *testing.T) {
	binding, err := BindSecret(SecretRef{ID: secretID, Version: 1}, []byte("v"))
	if err != nil {
		t.Fatal(err)
	}
	encode := func(secrets ...SecretBinding) []byte {
		data, err := json.Marshal(TaskInput{FingerprintKey: make([]byte, FingerprintKeyBytes), Secrets: secrets,
			Items: []TaskItem{{ID: "a", Type: TypeFile, Spec: json.RawMessage(`{}`)}}})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	input, err := DecodeTaskInput(encode(binding), false)
	if err != nil || len(input.Secrets) != 1 || input.Secrets[0].Digest != binding.Digest {
		t.Fatalf("DecodeTaskInput() = %+v, %v", input.Secrets, err)
	}
	short, plain := binding, binding
	short.Salt, plain.Digest = short.Salt[:16], "v"
	for name, bad := range map[string][]byte{
		"short salt": encode(short), "bad digest": encode(plain), "repeated": encode(binding, binding),
		"a value": bytes.Replace(encode(binding), []byte(`"salt"`), []byte(`"value":"dg==","salt"`), 1),
	} {
		if _, err := DecodeTaskInput(bad, false); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
