package agents

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// invopop/jsonschema reads a jsonschema tag as comma-separated key=value
// pairs, and drops plain prose without a word. A tool's description then
// never reaches the model. research's search lost the list of its sources
// that way, and Flash-Lite asked it for "google" (#428). Free text goes in
// a jsonschema_description tag.
func TestSchemaTagsAreKeyValues(t *testing.T) {
	prose := regexp.MustCompile(`jsonschema:"(?:[^"=]*,)?[^"=,]*[ .][^"=,]*"`)
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			if m := prose.FindString(line); m != "" {
				t.Errorf("%s:%d: %s is prose, which invopop drops. Use jsonschema_description.", path, i+1, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
