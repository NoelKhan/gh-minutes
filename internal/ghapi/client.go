// Package ghapi is the only way gh-minutes talks to GitHub. Its Client has a
// single method, Get: the tool never writes to GitHub. Three implementations:
// REST (live, via go-gh and the gh login), Fixture (recorded responses from a
// JSON file, used by the tests) and Recorder (wraps a live client and saves
// every response it sees in the fixture format).
package ghapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"sync"

	"github.com/cli/go-gh/v2/pkg/api"
)

// ErrNotFound is returned (wrapped) for a 404, such as a repo with no
// .github/workflows folder.
var ErrNotFound = errors.New("not found")

// Client fetches one REST path (no leading slash, query included) and returns
// the raw response body.
type Client interface {
	Get(path string) ([]byte, error)
}

// REST is the live client. It uses the gh CLI's login (or GH_TOKEN).
type REST struct{ c *api.RESTClient }

// NewREST builds a live client from the gh configuration.
func NewREST() (*REST, error) {
	c, err := api.DefaultRESTClient()
	if err != nil {
		return nil, fmt.Errorf("gh login not found (run gh auth login or set GH_TOKEN): %w", err)
	}
	return &REST{c: c}, nil
}

// Get issues one GET request.
func (r *REST) Get(path string) ([]byte, error) {
	resp, err := r.c.Request(http.MethodGet, path, nil)
	if err != nil {
		var he *api.HTTPError
		if errors.As(err, &he) && he.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%s: %w", path, ErrNotFound)
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return io.ReadAll(resp.Body)
}

// Fixture answers from a recorded map of path -> response body.
type Fixture struct{ m map[string]json.RawMessage }

// LoadFixture reads a fixture file written by Recorder.Save or the demo generator.
func LoadFixture(file string) (*Fixture, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return &Fixture{m: m}, nil
}

// NewFixture wraps an in-memory map (tests).
func NewFixture(m map[string]json.RawMessage) *Fixture { return &Fixture{m: m} }

// Get returns the recorded body, or ErrNotFound.
func (f *Fixture) Get(path string) ([]byte, error) {
	b, ok := f.m[path]
	if !ok {
		return nil, fmt.Errorf("%s: %w (no recorded response)", path, ErrNotFound)
	}
	return b, nil
}

// Recorder passes requests to Inner and keeps every successful response.
type Recorder struct {
	Inner Client
	mu    sync.Mutex
	m     map[string]json.RawMessage
}

// Get forwards to Inner and records the body.
func (r *Recorder) Get(path string) ([]byte, error) {
	b, err := r.Inner.Get(path)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string]json.RawMessage{}
	}
	if json.Valid(b) {
		r.m[path] = append(json.RawMessage(nil), b...)
	}
	return b, nil
}

// Save writes the recorded responses with sorted keys, so recordings diff well.
func (r *Recorder) Save(file string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return WriteFixture(file, r.m)
}

// WriteFixture writes a path -> body map as indented JSON with sorted keys.
func WriteFixture(file string, m map[string]json.RawMessage) error {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, "{\n"); err != nil {
		return err
	}
	for i, k := range keys {
		kb, _ := json.Marshal(k)
		sep := ",\n"
		if i == len(keys)-1 {
			sep = "\n"
		}
		if _, err := fmt.Fprintf(f, "  %s: %s%s", kb, compact(m[k]), sep); err != nil {
			return err
		}
	}
	if _, err := io.WriteString(f, "}\n"); err != nil {
		return err
	}
	return f.Close()
}

func compact(b json.RawMessage) []byte {
	var out bytes.Buffer
	if err := json.Compact(&out, b); err != nil {
		return b
	}
	return out.Bytes()
}
