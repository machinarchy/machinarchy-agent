package configv1

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// FuzzDecodeDocument: the controller decodes whatever a user submits and the
// executor whatever a signed task holds. Neither step panics, and an error
// holds only strings of a fixed shape, never a submitted value.
func FuzzDecodeDocument(f *testing.F) {
	seeds, err := filepath.Glob(filepath.Join("testdata", "*", "*.json"))
	if err != nil {
		f.Fatal(err)
	}
	for _, name := range seeds {
		data, err := os.ReadFile(name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	pointer := regexp.MustCompile(`^(/([0-9]+|[A-Za-z][A-Za-z0-9_]{0,31}))*$`)
	f.Fuzz(func(t *testing.T, data []byte) {
		document, err := DecodeDocument(data)
		if err == nil {
			err = document.Validate()
		}
		if err == nil {
			for _, item := range document.Items {
				if _, _, err := TargetKey(item); err != nil {
					t.Fatalf("valid item has no target key: %v", err)
				}
			}
			return
		}
		var refused Errors
		if !errors.As(err, &refused) || len(refused) == 0 || len(refused) > MaxErrors {
			t.Fatalf("unexpected error: %v", err)
		}
		for _, refusal := range refused {
			if refusal.ItemID != "" && !validItemID(refusal.ItemID) {
				t.Fatalf("error carries an invalid item id: %+v", refusal)
			}
			if !pointer.MatchString(refusal.Field) {
				t.Fatalf("error carries an unbounded field: %+v", refusal)
			}
		}
	})
}
