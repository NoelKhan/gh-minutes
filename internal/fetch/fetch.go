// Package fetch pulls one month of runs, their jobs and the workflow files
// for a repo, with paging, a worker pool and the immutable-response cache.
package fetch

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/NoelKhan/gh-minutes/internal/cache"
	"github.com/NoelKhan/gh-minutes/internal/ghapi"
	"github.com/NoelKhan/gh-minutes/internal/model"
	"github.com/NoelKhan/gh-minutes/internal/workflow"
)

// PerPage is the page size used for every list call.
const PerPage = 100

// maxListResults is GitHub's cap on results for one filtered runs query.
const maxListResults = 1000

// RepoData is everything the report needs about one repo.
type RepoData struct {
	Repo      model.Repo
	Runs      []model.Run
	Jobs      map[int64][]model.Job // by run id, all attempts
	Workflows map[string]*workflow.Workflow
	Warnings  []string
}

// Options controls a fetch.
type Options struct {
	From, To time.Time // [From, To) in UTC
	Workers  int
}

// Repo fetches one repository.
func Repo(c *cache.Client, fullName string, opt Options) (*RepoData, error) {
	d := &RepoData{Jobs: map[int64][]model.Job{}, Workflows: map[string]*workflow.Workflow{}}
	if err := getJSON(c.Get, "repos/"+fullName, &d.Repo); err != nil {
		return nil, err
	}
	runs, err := listRuns(c, fullName, opt.From, opt.To)
	if err != nil {
		return nil, err
	}
	d.Runs = runs
	if d.Repo.Billed() {
		// Jobs of public repos are free; skip the per-run calls.
		if err := d.fetchJobs(c, fullName, opt.Workers); err != nil {
			return nil, err
		}
	}
	d.fetchWorkflows(c, fullName)
	return d, nil
}

func getJSON(get func(string) ([]byte, error), path string, v any) error {
	b, err := get(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// RunsPath builds the runs-list path. Exported so fixtures use the same keys.
func RunsPath(repo string, from, to time.Time, page int) string {
	q := url.Values{}
	q.Set("created", from.UTC().Format("2006-01-02T15:04:05Z")+".."+to.UTC().Add(-time.Second).Format("2006-01-02T15:04:05Z"))
	q.Set("per_page", fmt.Sprint(PerPage))
	q.Set("page", fmt.Sprint(page))
	return "repos/" + repo + "/actions/runs?" + q.Encode()
}

// JobsPath builds the jobs-list path for a run.
func JobsPath(repo string, runID int64, page int) string {
	return fmt.Sprintf("repos/%s/actions/runs/%d/jobs?filter=all&page=%d&per_page=%d", repo, runID, page, PerPage)
}

// listRuns pages through a window; if GitHub would cap it, splits it in half.
func listRuns(c *cache.Client, repo string, from, to time.Time) ([]model.Run, error) {
	var first model.RunsPage
	if err := getJSON(c.Get, RunsPath(repo, from, to, 1), &first); err != nil {
		return nil, err
	}
	if first.TotalCount > maxListResults && to.Sub(from) > time.Hour {
		mid := from.Add(to.Sub(from) / 2).Truncate(time.Hour)
		if !mid.After(from) {
			mid = from.Add(time.Hour)
		}
		a, err := listRuns(c, repo, from, mid)
		if err != nil {
			return nil, err
		}
		b, err := listRuns(c, repo, mid, to)
		if err != nil {
			return nil, err
		}
		return append(a, b...), nil
	}
	runs := first.Runs
	for page := 2; len(first.Runs) == PerPage && (page-1)*PerPage < first.TotalCount; page++ {
		var p model.RunsPage
		if err := getJSON(c.Get, RunsPath(repo, from, to, page), &p); err != nil {
			return nil, err
		}
		runs = append(runs, p.Runs...)
		if len(p.Runs) < PerPage {
			break
		}
	}
	return runs, nil
}

func (d *RepoData) fetchJobs(c *cache.Client, repo string, workers int) error {
	if workers < 1 {
		workers = 1
	}
	type result struct {
		id   int64
		jobs []model.Job
		err  error
	}
	ids := make(chan model.Run)
	out := make(chan result)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := range ids {
				jobs, err := runJobs(c, repo, r)
				out <- result{r.ID, jobs, err}
			}
		}()
	}
	go func() {
		for _, r := range d.Runs {
			ids <- r
		}
		close(ids)
		wg.Wait()
		close(out)
	}()
	var errs []error
	for res := range out {
		if res.err != nil {
			errs = append(errs, res.err)
			continue
		}
		d.Jobs[res.id] = res.jobs
	}
	return errors.Join(errs...)
}

func runJobs(c *cache.Client, repo string, r model.Run) ([]model.Job, error) {
	get := c.Get
	if r.Status == "completed" {
		get = c.GetImmutable
	}
	var jobs []model.Job
	for page := 1; ; page++ {
		var p model.JobsPage
		if err := getJSON(get, JobsPath(repo, r.ID, page), &p); err != nil {
			return nil, err
		}
		jobs = append(jobs, p.Jobs...)
		if len(p.Jobs) < PerPage || len(jobs) >= p.TotalCount {
			return jobs, nil
		}
	}
}

func (d *RepoData) fetchWorkflows(c *cache.Client, repo string) {
	var entries []model.Content
	if err := getJSON(c.Get, "repos/"+repo+"/contents/.github/workflows", &entries); err != nil {
		if !errors.Is(err, ghapi.ErrNotFound) {
			d.Warnings = append(d.Warnings, "workflow files not read: "+err.Error())
		}
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	for _, e := range entries {
		if e.Type != "file" || !(strings.HasSuffix(e.Name, ".yml") || strings.HasSuffix(e.Name, ".yaml")) {
			continue
		}
		var f model.Content
		if err := getJSON(c.Get, "repos/"+repo+"/contents/"+e.Path, &f); err != nil {
			d.Warnings = append(d.Warnings, "workflow not read: "+err.Error())
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
		if err != nil {
			d.Warnings = append(d.Warnings, e.Path+": bad base64")
			continue
		}
		w, err := workflow.Parse(e.Path, raw)
		if err != nil {
			d.Warnings = append(d.Warnings, err.Error())
			continue
		}
		d.Workflows[e.Path] = w
	}
}

// OwnerRepos lists an owner's non-archived repos; "@me" means the
// authenticated user (private repos included).
func OwnerRepos(c ghapi.Client, owner string) ([]string, error) {
	base := "users/" + owner + "/repos?type=owner"
	if owner == "@me" {
		base = "user/repos?affiliation=owner"
	}
	var names []string
	for page := 1; ; page++ {
		var repos []model.Repo
		if err := getJSON(c.Get, fmt.Sprintf("%s&page=%d&per_page=%d", base, page, PerPage), &repos); err != nil {
			return nil, err
		}
		for _, r := range repos {
			if !r.Archived {
				names = append(names, r.FullName)
			}
		}
		if len(repos) < PerPage {
			sort.Strings(names)
			return names, nil
		}
	}
}
