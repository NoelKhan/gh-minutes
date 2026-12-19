package fetch

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NoelKhan/gh-minutes/internal/cache"
	"github.com/NoelKhan/gh-minutes/internal/ghapi"
)

// counting answers runs queries from a generator and counts calls.
type counting struct {
	mu    sync.Mutex
	calls map[string]int
	total int // runs in the whole month
	from  time.Time
	step  time.Duration
}

func (c *counting) Get(path string) ([]byte, error) {
	c.mu.Lock()
	c.calls[path]++
	c.mu.Unlock()
	switch {
	case path == "repos/o/r":
		return []byte(`{"full_name":"o/r","private":true}`), nil
	case strings.HasPrefix(path, "repos/o/r/contents/"):
		return nil, fmt.Errorf("x: %w", ghapi.ErrNotFound)
	case strings.Contains(path, "/jobs?"):
		var id int64
		_, _ = fmt.Sscanf(path, "repos/o/r/actions/runs/%d/", &id)
		return []byte(fmt.Sprintf(`{"total_count":1,"jobs":[{"id":%d,"name":"j","status":"completed"}]}`, id)), nil
	case strings.Contains(path, "/actions/runs?"):
		// one run per hour; answer only the slice for this window and page
		q := path[strings.Index(path, "?")+1:]
		var lo, hi time.Time
		var page int
		for _, kv := range strings.Split(q, "&") {
			k, v, _ := strings.Cut(kv, "=")
			switch k {
			case "created":
				v = strings.ReplaceAll(v, "%3A", ":")
				a, b, _ := strings.Cut(v, "..")
				lo, _ = time.Parse(time.RFC3339, a)
				hi, _ = time.Parse(time.RFC3339, b)
			case "page":
				_, _ = fmt.Sscan(v, &page)
			}
		}
		var ids []int64
		for i := 0; i < c.total; i++ {
			t := c.from.Add(time.Duration(i) * c.step)
			if !t.Before(lo) && !t.After(hi) {
				ids = append(ids, int64(i+1))
			}
		}
		start := (page - 1) * PerPage
		end := min(start+PerPage, len(ids))
		runs := []map[string]any{}
		for _, id := range ids[min(start, len(ids)):end] {
			runs = append(runs, map[string]any{"id": id, "status": "completed"})
		}
		return json.Marshal(map[string]any{"total_count": len(ids), "workflow_runs": runs})
	}
	return nil, fmt.Errorf("%s: %w", path, ghapi.ErrNotFound)
}

func TestPagingSplitAndCache(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 1, 0)
	// a run every 20 minutes: 2,232 runs, over GitHub's 1,000-result cap, so the window splits
	api := &counting{calls: map[string]int{}, total: 2232, from: from, step: 20 * time.Minute}
	st, err := cache.Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	c := &cache.Client{Inner: api, Store: st}
	d, err := Repo(c, "o/r", Options{From: from, To: to, Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Runs) != 2232 || len(d.Jobs) != 2232 {
		t.Fatalf("runs %d jobs %d", len(d.Runs), len(d.Jobs))
	}
	seen := map[int64]bool{}
	for _, r := range d.Runs {
		if seen[r.ID] {
			t.Fatalf("run %d twice", r.ID)
		}
		seen[r.ID] = true
	}
	splits := 0
	for p := range api.calls {
		if strings.Contains(p, "/actions/runs?") && strings.Contains(p, "page=1&") {
			splits++
		}
	}
	if splits < 3 {
		t.Errorf("window not split: %d first-page queries", splits)
	}
	if len(d.Warnings) != 0 || len(d.Workflows) != 0 {
		t.Errorf("a repo without workflows is not an error: %v", d.Warnings)
	}
	if _, m := c.Stats(); m != 2232 {
		t.Errorf("first fetch misses %d", m)
	}
	// second report: every finished run's jobs come from the cache
	c2 := &cache.Client{Inner: api, Store: st}
	if _, err := Repo(c2, "o/r", Options{From: from, To: to, Workers: 4}); err != nil {
		t.Fatal(err)
	}
	if h, m := c2.Stats(); h != 2232 || m != 0 {
		t.Errorf("second fetch hits %d misses %d", h, m)
	}
}

func TestMissingFixtureIsAnError(t *testing.T) {
	c := &cache.Client{Inner: ghapi.NewFixture(map[string]json.RawMessage{})}
	if _, err := Repo(c, "o/nope", Options{}); err == nil {
		t.Fatal("no error")
	}
}

func TestOwnerReposSkipsArchived(t *testing.T) {
	f := ghapi.NewFixture(map[string]json.RawMessage{
		"user/repos?affiliation=owner&page=1&per_page=100": json.RawMessage(`[{"full_name":"me/b"},{"full_name":"me/a"},{"full_name":"me/old","archived":true}]`),
	})
	got, err := OwnerRepos(f, "@me")
	if err != nil || strings.Join(got, ",") != "me/a,me/b" {
		t.Fatalf("%v %v", got, err)
	}
}
