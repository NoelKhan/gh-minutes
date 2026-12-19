package ghapi

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type stub map[string]string

func (s stub) Get(p string) ([]byte, error) {
	if b, ok := s[p]; ok {
		return []byte(b), nil
	}
	return nil, ErrNotFound
}

func TestRecordThenReplay(t *testing.T) {
	r := &Recorder{Inner: stub{"b": `{"x": 1}`, "a": `[1, 2]`, "bad": `not json`}}
	for _, p := range []string{"b", "a", "bad"} {
		if _, err := r.Get(p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Get("missing"); err == nil {
		t.Fatal("missing path did not fail")
	}
	file := filepath.Join(t.TempDir(), "rec.json")
	if err := r.Save(file); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(file)
	if string(raw) != "{\n  \"a\": [1,2],\n  \"b\": {\"x\":1}\n}\n" {
		t.Errorf("recording:\n%s", raw)
	}
	f, err := LoadFixture(file)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := f.Get("b"); err != nil || string(b) != `{"x":1}` {
		t.Errorf("replay: %s %v", b, err)
	}
	if _, err := f.Get("c"); !errors.Is(err, ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		t.Error("recording is not JSON")
	}
}
