// Package demo generates a deterministic fixture: three repos of a made-up
// "acme" account for December 2026, in the same path -> response format the
// --record flag writes. Every rule has something to find in it.
//
//	acme/app       private, busy: CI matrix, superseded PR runs, docs commits,
//	               Dependabot PRs, a runaway job, a macOS release job that
//	               needs no macOS, a real iOS job, self-hosted E2E, Dependabot
//	               update jobs
//	acme/old-tool  private, last push in September, nightly cron
//	acme/site      public (free)
package demo

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/NoelKhan/gh-minutes/internal/fetch"
)

// Now is the "current time" the demo report is taken at.
var Now = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

// Month is the demo month.
var Month = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

type job struct {
	name   string
	labels []string
	group  string
	mins   int // rounded-up minutes this job bills; wall time is mins*60-40 s
	done   bool
	failed bool
}

type run struct {
	id      int64
	repo    string
	name    string
	path    string
	event   string
	branch  string
	actor   string
	message string
	created time.Time
	jobs    []job
	running bool
}

var (
	ubuntu  = []string{"ubuntu-latest"}
	windows = []string{"windows-latest"}
	macos   = []string{"macos-latest"}
	selfMac = []string{"self-hosted", "macOS", "ARM64"}
)

const (
	ciYML = `name: CI
on:
  push:
    branches: [main]
  pull_request:
jobs:
  test:
    runs-on: ubuntu-latest
    strategy:
      matrix:
        go: ['1.26', '1.27']
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with:
          go-version: ${{ matrix.go }}
      - run: go test ./...
  lint:
    runs-on: ubuntu-latest
    timeout-minutes: 10
    steps:
      - uses: actions/checkout@v7
      - run: go vet ./... || true
  windows:
    runs-on: windows-latest
    timeout-minutes: 20
    steps:
      - uses: actions/checkout@v7
      - run: go test ./...
`
	releaseYML = `name: Release
on:
  push:
    tags: ['v*']
jobs:
  build-mac:
    runs-on: macos-latest
    timeout-minutes: 30
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
      - run: go build -o dist/app ./cmd/app
      - uses: actions/upload-artifact@v7
        with:
          path: dist/
`
	iosYML = `name: iOS
on:
  push:
    branches: [main]
    paths: ['ios/**']
concurrency:
  group: ios-${{ github.ref }}
  cancel-in-progress: true
jobs:
  ios:
    runs-on: macos-latest
    timeout-minutes: 30
    steps:
      - uses: actions/checkout@v7
      - run: xcodebuild -scheme App -destination 'platform=iOS Simulator,name=iPhone 17' test
`
	e2eYML = `name: E2E
on:
  push:
    branches: [main]
    paths-ignore: ['**/*.md']
concurrency:
  group: e2e-${{ github.ref }}
  cancel-in-progress: true
jobs:
  e2e:
    runs-on: [self-hosted, macOS]
    timeout-minutes: 15
    steps:
      - uses: actions/checkout@v7
      - run: make e2e
`
	nightlyYML = `name: Nightly
on:
  schedule:
    - cron: '0 3 * * *'
  workflow_dispatch:
concurrency: nightly
jobs:
  check:
    runs-on: ubuntu-latest
    timeout-minutes: 15
    steps:
      - uses: actions/checkout@v7
      - run: ./check.sh
`
	siteYML = `name: Site
on: [push]
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - run: npm ci && npm run build
      - run: npm run lint || true
`
)

// Fixture builds the path -> response map.
func Fixture() map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	put := func(path string, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		m[path] = b
	}
	day := func(d, h, min int) time.Time { return time.Date(2026, 12, d, h, min, 0, 0, time.UTC) }

	var runs []run
	var id int64 = 9000
	add := func(r run) {
		id++
		r.id = id
		runs = append(runs, r)
	}
	ciJobs := func(test127 int) []job {
		return []job{
			{name: "test (1.26)", labels: ubuntu, mins: 6, done: true},
			{name: "test (1.27)", labels: ubuntu, mins: test127, done: true},
			{name: "lint", labels: ubuntu, mins: 2, done: true},
			{name: "windows", labels: windows, mins: 5, done: true},
		}
	}
	ci := func(r run) run { r.repo, r.name, r.path = "acme/app", "CI", ".github/workflows/ci.yml"; return r }

	for d := 1; d <= 19; d++ {
		// two pushes to main a day; every third day the morning one is a docs commit
		msg := fmt.Sprintf("feat: change %d", d)
		if d%3 == 0 {
			msg = fmt.Sprintf("docs: update readme %d", d)
		}
		t127 := 6
		if d == 10 {
			t127 = 125 // hung test, no timeout-minutes
		}
		add(ci(run{event: "push", branch: "main", actor: "dev", message: msg, created: day(d, 9, 0), jobs: ciJobs(t127)}))
		if d < 19 {
			add(ci(run{event: "push", branch: "main", actor: "dev", message: "fix: follow-up", created: day(d, 15, 0), jobs: ciJobs(6)}))
		}
		// PR branches on even days: a second push three minutes after the first
		if d%2 == 0 {
			b := fmt.Sprintf("feat-%d", d)
			add(ci(run{event: "pull_request", branch: b, actor: "dev", message: "wip", created: day(d, 10, 0), jobs: ciJobs(6)}))
			add(ci(run{event: "pull_request", branch: b, actor: "dev", message: "wip 2", created: day(d, 10, 3), jobs: ciJobs(6)}))
		}
		// self-hosted E2E twice a day (free)
		for _, h := range []int{9, 15} {
			if d == 19 && h == 15 {
				continue
			}
			add(run{repo: "acme/app", name: "E2E", path: ".github/workflows/e2e.yml", event: "push", branch: "main", actor: "dev",
				message: "e2e", created: day(d, h, 1), jobs: []job{{name: "e2e", labels: selfMac, group: "Default", mins: 8, done: true}}})
		}
		// nightly cron on the idle repo
		add(run{repo: "acme/old-tool", name: "Nightly", path: ".github/workflows/nightly.yml", event: "schedule", branch: "main", actor: "dev",
			created: day(d, 3, 0), jobs: []job{{name: "check", labels: ubuntu, mins: 3, done: true, failed: true}}})
	}
	for _, d := range []int{4, 11, 18} {
		add(ci(run{event: "pull_request", branch: fmt.Sprintf("dependabot/go_modules/x-%d", d), actor: "dependabot[bot]",
			message: "build(deps): bump x", created: day(d, 6, 0), jobs: ciJobs(6)}))
	}
	for _, d := range []int{1, 8, 15} {
		add(run{repo: "acme/app", name: "Dependabot Updates", path: "dynamic/dependabot/dependabot-updates", event: "dynamic",
			branch: "main", actor: "dependabot[bot]", created: day(d, 5, 0), jobs: []job{{name: "Dependabot", labels: ubuntu, mins: 2, done: true}}})
	}
	for _, d := range []int{5, 12, 19} {
		add(run{repo: "acme/app", name: "Release", path: ".github/workflows/release.yml", event: "push", branch: fmt.Sprintf("v1.%d.0", d),
			actor: "dev", message: "release", created: day(d, 8, 0), jobs: []job{{name: "build-mac", labels: macos, mins: 12, done: true}}})
	}
	for _, d := range []int{7, 14} {
		add(run{repo: "acme/app", name: "iOS", path: ".github/workflows/ios.yml", event: "push", branch: "main",
			actor: "dev", message: "feat(ios): screen", created: day(d, 11, 0), jobs: []job{{name: "ios", labels: macos, mins: 20, done: true}}})
	}
	// still running at report time: not cached, unfinished job not billed yet
	add(ci(run{event: "push", branch: "main", actor: "dev", message: "feat: late", created: day(19, 11, 55), running: true,
		jobs: []job{{name: "lint", labels: ubuntu, mins: 2, done: true}, {name: "test (1.26)", labels: ubuntu, mins: 6}}}))
	for _, d := range []int{2, 9, 16} {
		add(run{repo: "acme/site", name: "Site", path: ".github/workflows/site.yml", event: "push", branch: "main", actor: "dev",
			message: "post", created: day(d, 12, 0), jobs: []job{{name: "build", labels: ubuntu, mins: 4, done: true}}})
	}

	repos := []struct {
		name    string
		private bool
		pushed  time.Time
		files   map[string]string
	}{
		{"acme/app", true, day(19, 11, 55), map[string]string{"ci.yml": ciYML, "release.yml": releaseYML, "ios.yml": iosYML, "e2e.yml": e2eYML}},
		{"acme/old-tool", true, time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC), map[string]string{"nightly.yml": nightlyYML}},
		{"acme/site", false, day(16, 12, 0), map[string]string{"site.yml": siteYML}},
	}
	var ownerList []map[string]any
	for _, rp := range repos {
		vis := "public"
		if rp.private {
			vis = "private"
		}
		meta := map[string]any{"full_name": rp.name, "private": rp.private, "visibility": vis, "default_branch": "main",
			"pushed_at": rp.pushed.Format(time.RFC3339), "archived": false, "fork": false}
		put("repos/"+rp.name, meta)
		ownerList = append(ownerList, meta)

		var entries []map[string]any
		names := make([]string, 0, len(rp.files))
		for n := range rp.files {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			p := ".github/workflows/" + n
			entries = append(entries, map[string]any{"name": n, "path": p, "type": "file"})
			put("repos/"+rp.name+"/contents/"+p, map[string]any{"name": n, "path": p, "type": "file", "encoding": "base64",
				"content": base64.StdEncoding.EncodeToString([]byte(rp.files[n]))})
		}
		entries = append(entries, map[string]any{"name": "README", "path": ".github/workflows/README", "type": "file"})
		put("repos/"+rp.name+"/contents/.github/workflows", entries)

		// runs, newest first, paged
		var mine []run
		for _, r := range runs {
			if r.repo == rp.name {
				mine = append(mine, r)
			}
		}
		sort.Slice(mine, func(i, j int) bool { return mine[i].created.After(mine[j].created) })
		end := Month.AddDate(0, 1, 0)
		for page := 1; ; page++ {
			lo := (page - 1) * fetch.PerPage
			hi := min(lo+fetch.PerPage, len(mine))
			var payload []map[string]any
			for _, r := range mine[lo:hi] {
				payload = append(payload, runJSON(r))
			}
			if payload == nil {
				payload = []map[string]any{}
			}
			put(fetch.RunsPath(rp.name, Month, end, page), map[string]any{"total_count": len(mine), "workflow_runs": payload})
			if hi == len(mine) {
				break
			}
		}
		if rp.private {
			for _, r := range mine {
				put(fetch.JobsPath(rp.name, r.id, 1), map[string]any{"total_count": len(r.jobs), "jobs": jobsJSON(r)})
			}
		}
	}
	put("users/acme/repos?type=owner&page=1&per_page=100", ownerList)
	return m
}

func runStart(r run) time.Time { return r.created.Add(10 * time.Second) }

func runEnd(r run) time.Time {
	longest := 0
	for _, j := range r.jobs {
		longest = max(longest, j.mins)
	}
	return runStart(r).Add(time.Duration(longest)*time.Minute - 40*time.Second)
}

func runJSON(r run) map[string]any {
	status, conclusion := "completed", any("success")
	updated := runEnd(r)
	if r.running {
		status, conclusion, updated = "in_progress", nil, Now
	}
	if len(r.jobs) > 0 && r.jobs[0].failed {
		conclusion = "failure"
	}
	out := map[string]any{
		"id": r.id, "name": r.name, "path": r.path, "event": r.event, "head_branch": r.branch,
		"status": status, "conclusion": conclusion, "run_attempt": 1,
		"created_at": r.created.Format(time.RFC3339), "run_started_at": runStart(r).Format(time.RFC3339),
		"updated_at": updated.Format(time.RFC3339),
		"actor":      map[string]any{"login": r.actor}, "triggering_actor": map[string]any{"login": r.actor},
		"head_commit": nil,
	}
	if r.message != "" {
		out["head_commit"] = map[string]any{"message": r.message}
	}
	return out
}

func jobsJSON(r run) []map[string]any {
	var out []map[string]any
	for i, j := range r.jobs {
		group := j.group
		if group == "" {
			group = "GitHub Actions"
		}
		start := runStart(r)
		jo := map[string]any{
			"id": r.id*10 + int64(i), "run_id": r.id, "run_attempt": 1, "name": j.name, "workflow_name": r.name,
			"started_at": start.Format(time.RFC3339), "labels": j.labels, "runner_name": "runner-" + fmt.Sprint(i),
			"runner_group_name": group,
		}
		if j.done {
			jo["status"], jo["conclusion"] = "completed", "success"
			if j.failed {
				jo["conclusion"] = "failure"
			}
			jo["completed_at"] = start.Add(time.Duration(j.mins)*time.Minute - 40*time.Second).Format(time.RFC3339)
		} else {
			jo["status"], jo["conclusion"], jo["completed_at"] = "in_progress", nil, nil
		}
		out = append(out, jo)
	}
	return out
}
