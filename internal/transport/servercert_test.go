package transport

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVerifyServerWithoutCertificate(t *testing.T) {
	if err := verifyServer(nil, nil, "localhost", nil, time.Now()); err == nil {
		t.Fatal("accepted a server that sent no certificate")
	}
}

// InsecureSkipVerify is acceptable only beside the function that does the whole
// check instead, so it may stand nowhere else.
func TestSkipVerifyStandsInOnePlace(t *testing.T) {
	found := map[string]int{}
	for _, root := range []string{"../../cmd", "../../internal", "../../protocol"} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if n := strings.Count(string(source), "InsecureSkipVerify"); n > 0 {
				found[filepath.Base(path)] += n
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(found) != 1 || found["servercert.go"] != 1 {
		t.Fatalf("InsecureSkipVerify in %v, want once in servercert.go", found)
	}
}
