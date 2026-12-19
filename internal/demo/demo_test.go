package demo

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/NoelKhan/gh-minutes/internal/ghapi"
)

var update = flag.Bool("update", false, "rewrite testdata/demo/api.json")

// The committed fixture must match the generator, so e2e and the unit tests
// see the same data. Regenerate with: go test ./internal/demo -update
func TestFixtureIsCurrent(t *testing.T) {
	want := filepath.Join("..", "..", "testdata", "demo", "api.json")
	tmp := filepath.Join(t.TempDir(), "api.json")
	if err := ghapi.WriteFixture(tmp, Fixture()); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(tmp)
	if *update {
		if err := os.WriteFile(want, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old, err := os.ReadFile(want)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/demo -update)", err)
	}
	if !bytes.Equal(old, got) {
		t.Fatal("testdata/demo/api.json is stale: run go test ./internal/demo -update")
	}
}
