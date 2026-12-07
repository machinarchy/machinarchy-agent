package configv1

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"unicode/utf8"
)

// check refuses what encoding/json would silently accept: invalid UTF-8,
// unpaired surrogates, duplicate keys, deep nesting and trailing data. It
// returns an empty code for one well-formed value.
func check(data []byte, maxDepth int) Code {
	if len(data) > MaxSubmittedBytes {
		return CodeTooLarge
	}
	if !utf8.Valid(data) {
		return CodeInvalidDocument
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if code := walk(decoder, maxDepth); code != "" {
		return code
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return CodeInvalidDocument
	}
	if unpairedSurrogate(data) {
		return CodeInvalidDocument
	}
	return ""
}

// walk reads one value; depth is the number of containers it may still open.
func walk(decoder *json.Decoder, depth int) Code {
	token, err := decoder.Token()
	if err != nil {
		return CodeInvalidDocument
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return ""
	}
	if depth <= 0 {
		return CodeTooDeep
	}
	seen := map[string]bool{}
	for decoder.More() {
		if delimiter == '{' {
			key, err := decoder.Token()
			name, isName := key.(string)
			if err != nil || !isName {
				return CodeInvalidDocument
			}
			if seen[name] {
				return CodeDuplicateKey
			}
			seen[name] = true
		}
		if code := walk(decoder, depth-1); code != "" {
			return code
		}
	}
	if _, err := decoder.Token(); err != nil {
		return CodeInvalidDocument
	}
	return ""
}

// unpairedSurrogate finds a \u escape that encoding/json would replace with
// U+FFFD, changing the value. data must be valid JSON.
func unpairedSurrogate(data []byte) bool {
	escape := func(at int) (rune, bool) {
		if at+6 > len(data) || data[at] != '\\' || data[at+1] != 'u' {
			return 0, false
		}
		value, err := strconv.ParseUint(string(data[at+2:at+6]), 16, 16)
		return rune(value), err == nil
	}
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		unit, ok := escape(i)
		switch {
		case !ok:
			i++ // a two-byte escape such as \\ or \n
		case unit >= 0xDC00 && unit <= 0xDFFF:
			return true
		case unit >= 0xD800 && unit <= 0xDBFF:
			low, ok := escape(i + 6)
			if !ok || low < 0xDC00 || low > 0xDFFF {
				return true
			}
			i += 11
		default:
			i += 5
		}
	}
	return false
}

func first(raw json.RawMessage) byte {
	trimmed := bytes.TrimLeft(raw, " \t\r\n")
	if len(trimmed) == 0 {
		return 0
	}
	return trimmed[0]
}

// The decoders below match field names and JSON types exactly: unlike struct
// decoding, they neither fold case nor accept null.

func object(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if first(raw) != '{' || json.Unmarshal(raw, &fields) != nil {
		return nil, false
	}
	return fields, true
}

func array(raw json.RawMessage) ([]json.RawMessage, bool) {
	var values []json.RawMessage
	if first(raw) != '[' || json.Unmarshal(raw, &values) != nil {
		return nil, false
	}
	return values, true
}

func text(raw json.RawMessage) (string, bool) {
	var value string
	if first(raw) != '"' || json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}

func integer(raw json.RawMessage) (int64, bool) {
	value, err := strconv.ParseInt(string(bytes.TrimSpace(raw)), 10, 64)
	return value, err == nil
}

// unknown refuses every field that is not in known, in a stable order.
func unknown(fields map[string]json.RawMessage, errs *Errors, itemID, parent string, known ...string) {
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if !slices.Contains(known, name) {
			errs.add(itemID, child(parent, name), CodeUnsupportedItem)
		}
	}
}
