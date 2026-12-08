package configv1

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
)

// Secret values of a task (machinarchy ADR-079 §3). The signed task input holds
// one SecretBinding per reference and never a value. The values travel apart
// from it, as one SecretValues message, and are used only when they match.

const (
	// SecretSaltBytes is the length of a binding's random salt.
	SecretSaltBytes = 32
	// MaxSecretValueBytes bounds one value, and MaxSecretsBytes those of one
	// task together.
	MaxSecretValueBytes = MaxContentBytes
	MaxSecretsBytes     = 64 << 10
	// MaxSecretValuesMessage bounds an encoded SecretValues.
	MaxSecretValuesMessage = 128 << 10
)

// SecretBinding ties the value of one reference to the signed task.
type SecretBinding struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
	Salt    []byte `json:"salt"`
	// Digest is "sha256:" and the hex SHA-256 of the salt then the value.
	Digest string `json:"digest"`
}

// SecretValue is the value of one reference. It is never stored or logged.
type SecretValue struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
	Value   []byte `json:"value"`
}

// SecretValues is the message that carries the values of one task.
type SecretValues struct {
	Values []SecretValue `json:"values"`
}

// BindSecret makes the binding of a value with a fresh salt.
func BindSecret(ref SecretRef, value []byte) (SecretBinding, error) {
	salt := make([]byte, SecretSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return SecretBinding{}, err
	}
	return SecretBinding{ID: ref.ID, Version: ref.Version, Salt: salt, Digest: secretDigest(salt, value)}, nil
}

func secretDigest(salt, value []byte) string {
	sum := sha256.New()
	_, _ = sum.Write(salt)
	_, _ = sum.Write(value)
	return "sha256:" + hex.EncodeToString(sum.Sum(nil))
}

// EncodeSecretValues returns the one-line message of values, within its bounds.
func EncodeSecretValues(values []SecretValue) ([]byte, error) {
	if err := checkSecretValues(values); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(SecretValues{Values: values})
	if err != nil || len(encoded) > MaxSecretValuesMessage {
		return nil, errSecretValues
	}
	return encoded, nil
}

// errSecretValues says nothing about what was received.
var errSecretValues = errors.New("the secret values message is invalid")

// DecodeSecretValues reads a SecretValues message. Its error never quotes it.
func DecodeSecretValues(data []byte) ([]SecretValue, error) {
	if len(data) > MaxSecretValuesMessage {
		return nil, errSecretValues
	}
	var message SecretValues
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&message) != nil {
		return nil, errSecretValues
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errSecretValues
	}
	if err := checkSecretValues(message.Values); err != nil {
		return nil, err
	}
	return message.Values, nil
}

func checkSecretValues(values []SecretValue) error {
	if len(values) > MaxItems {
		return errSecretValues
	}
	total := 0
	seen := map[SecretRef]bool{}
	for _, value := range values {
		ref := SecretRef{ID: value.ID, Version: value.Version}
		total += len(value.Value)
		if !validSecretRef(ref) || seen[ref] || len(value.Value) == 0 || len(value.Value) > MaxSecretValueBytes {
			return errSecretValues
		}
		seen[ref] = true
	}
	if total > MaxSecretsBytes {
		return errSecretValues
	}
	return nil
}

func validSecretRef(ref SecretRef) bool {
	return uuidPattern.MatchString(ref.ID) && ref.Version >= 1 && ref.Version <= MaxSecretVersion
}

// MatchSecrets returns, by reference, the values that match a binding of the
// task. Every other value is dropped.
func MatchSecrets(bindings []SecretBinding, values []SecretValue) map[SecretRef][]byte {
	matched := map[SecretRef][]byte{}
	for _, binding := range bindings {
		for _, value := range values {
			if value.ID != binding.ID || value.Version != binding.Version {
				continue
			}
			if subtle.ConstantTimeCompare([]byte(secretDigest(binding.Salt, value.Value)), []byte(binding.Digest)) == 1 {
				matched[SecretRef{ID: value.ID, Version: value.Version}] = value.Value
			}
		}
	}
	return matched
}

// FilterSecretValues returns the message holding only the values of message
// that match a binding, nil when none does, and whether every binding has one.
func FilterSecretValues(bindings []SecretBinding, message []byte) (filtered []byte, complete bool) {
	values, err := DecodeSecretValues(message)
	if err != nil {
		return nil, false
	}
	matched := MatchSecrets(bindings, values)
	kept := slices.DeleteFunc(values, func(v SecretValue) bool {
		_, ok := matched[SecretRef{ID: v.ID, Version: v.Version}]
		return !ok
	})
	if len(kept) == 0 {
		return nil, false
	}
	if filtered, err = EncodeSecretValues(kept); err != nil {
		return nil, false
	}
	return filtered, len(matched) == len(bindings)
}

// decodeSecretBindings reads the "secrets" member of a task input.
func decodeSecretBindings(raw json.RawMessage, errs *Errors) []SecretBinding {
	entries, isArray := array(raw)
	if !isArray || len(entries) == 0 || len(entries) > MaxItems {
		errs.add("", "/secrets", CodeInvalidValue)
		return nil
	}
	var bindings []SecretBinding
	seen := map[SecretRef]bool{}
	for _, entry := range entries {
		var binding SecretBinding
		decoder := json.NewDecoder(bytes.NewReader(entry))
		decoder.DisallowUnknownFields()
		err := decoder.Decode(&binding)
		ref := SecretRef{ID: binding.ID, Version: binding.Version}
		if err != nil || !validSecretRef(ref) || seen[ref] || len(binding.Salt) != SecretSaltBytes ||
			!fingerprintPattern.MatchString(binding.Digest) {
			errs.add("", "/secrets", CodeInvalidValue)
			return nil
		}
		seen[ref] = true
		bindings = append(bindings, binding)
	}
	return bindings
}
