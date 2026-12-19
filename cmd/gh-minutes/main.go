// Command gh-minutes estimates GitHub Actions billed minutes from workflow
// run and job timings, attributes them, forecasts the month and checks the
// workflows for cheap savings. Install as a gh extension and run `gh minutes`.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NoelKhan/gh-minutes/internal/billing"
	"github.com/NoelKhan/gh-minutes/internal/cache"
	"github.com/NoelKhan/gh-minutes/internal/fetch"
	"github.com/NoelKhan/gh-minutes/internal/ghapi"
	"github.com/NoelKhan/gh-minutes/internal/report"
	"github.com/cli/go-gh/v2/pkg/repository"
)

var version = "dev"

// Exit codes.
const (
	exitOK    = 0
	exitErr   = 1
	exitUsage = 2
	exitGate  = 3
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

type list []string

func (l *list) String() string { return strings.Join(*l, ",") }
func (l *list) Set(s string) error {
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			*l = append(*l, p)
		}
	}
	return nil
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("gh-minutes", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var repos list
	fs.Var(&repos, "repo", "owner/name to report on (repeatable or comma-separated; default: the current git repo)")
	owner := fs.String("owner", "", "report on every non-archived repo of this user or org (@me for yours, private included)")
	month := fs.String("month", "", "month to report, YYYY-MM in UTC (default: this month)")
	quota := fs.Float64("quota", 3000, "included minutes per month (Free 2000, Pro 3000, Team 3000, Enterprise 50000)")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	failAt := fs.Float64("fail-at", 0, "exit 3 if the month-end forecast reaches this percent of the quota (0 = off)")
	top := fs.Int("top", 8, "rows per table in the text report")
	mult := fs.String("multiplier", "", "override minute multipliers, e.g. linux=1,windows=2,macos=10")
	actual := fs.Float64("actual", 0, "billed minutes from your invoice for this month, to print the estimate's error")
	cachePath := fs.String("cache", "", "SQLite cache file (default: $GH_MINUTES_CACHE or the user cache dir)")
	noCache := fs.Bool("no-cache", false, "do not read or write the cache")
	fixtures := fs.String("fixtures", "", "answer API calls from a recorded fixture file instead of GitHub (offline)")
	record := fs.String("record", "", "save every API response to this fixture file")
	nowFlag := fs.String("now", "", "pretend the current time is this RFC 3339 time (reproducible reports)")
	workers := fs.Int("workers", 8, "parallel job requests")
	showVersion := fs.Bool("version", false, "print the version")
	fs.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "usage: gh minutes [flags]\n\nEstimate GitHub Actions billed minutes, forecast the month and find savings.\nRead-only: it only makes GET requests.\n\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if *showVersion {
		_, _ = fmt.Fprintln(stdout, "gh-minutes", version)
		return exitOK
	}
	fail := func(code int, format string, a ...any) int {
		_, _ = fmt.Fprintf(stderr, "gh-minutes: "+format+"\n", a...)
		return code
	}
	if fs.NArg() > 0 {
		return fail(exitUsage, "unexpected argument %q", fs.Arg(0))
	}
	if *fixtures != "" && *record != "" {
		return fail(exitUsage, "--fixtures and --record cannot be combined")
	}

	now := time.Now().UTC()
	if *nowFlag != "" {
		t, err := time.Parse(time.RFC3339, *nowFlag)
		if err != nil {
			return fail(exitUsage, "--now: %v", err)
		}
		now = t.UTC()
	}
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	if *month != "" {
		t, err := time.Parse("2006-01", *month)
		if err != nil {
			return fail(exitUsage, "--month: want YYYY-MM")
		}
		start = t.UTC()
	}
	if start.After(now) {
		return fail(exitUsage, "--month %s is in the future", start.Format("2006-01"))
	}
	end := start.AddDate(0, 1, 0)
	mults, err := billing.Parse(*mult)
	if err != nil {
		return fail(exitUsage, "--multiplier: %v", err)
	}

	var client ghapi.Client
	var rec *ghapi.Recorder
	if *fixtures != "" {
		f, err := ghapi.LoadFixture(*fixtures)
		if err != nil {
			return fail(exitErr, "%v", err)
		}
		client = f
	} else {
		live, err := ghapi.NewREST()
		if err != nil {
			return fail(exitErr, "%v", err)
		}
		client = live
		if *record != "" {
			rec = &ghapi.Recorder{Inner: live}
			client = rec
		}
	}

	cc := &cache.Client{Inner: client}
	if !*noCache && *fixtures == "" {
		path := *cachePath
		if path == "" {
			path = os.Getenv("GH_MINUTES_CACHE")
		}
		if path == "" {
			dir, err := os.UserCacheDir()
			if err != nil {
				return fail(exitErr, "no cache dir (%v); pass --cache or --no-cache", err)
			}
			path = filepath.Join(dir, "gh-minutes", "cache.db")
		}
		st, err := cache.Open(path)
		if err != nil {
			return fail(exitErr, "cache %s: %v", path, err)
		}
		defer func() { _ = st.Close() }()
		cc.Store = st
	}

	if *owner != "" {
		names, err := fetch.OwnerRepos(client, *owner)
		if err != nil {
			return fail(exitErr, "listing %s: %v", *owner, err)
		}
		repos = append(repos, names...)
	}
	if len(repos) == 0 {
		cur, err := repository.Current()
		if err != nil {
			return fail(exitUsage, "no --repo or --owner, and not in a GitHub checkout: %v", err)
		}
		repos = append(repos, cur.Owner+"/"+cur.Name)
	}

	var data []*fetch.RepoData
	for _, name := range dedupe(repos) {
		d, err := fetch.Repo(cc, name, fetch.Options{From: start, To: end, Workers: *workers})
		if err != nil {
			return fail(exitErr, "%s: %v", name, err)
		}
		data = append(data, d)
	}
	if rec != nil {
		if err := rec.Save(*record); err != nil {
			return fail(exitErr, "saving %s: %v", *record, err)
		}
	}

	rep := report.Build(data, report.Options{Month: start, Now: now, Quota: *quota, Mult: mults, Top: *top, Actual: *actual})
	if hits, misses := cc.Stats(); cc.Store != nil && hits+misses > 0 && !*asJSON {
		defer func() { _, _ = fmt.Fprintf(stderr, "cache: %d job lists from cache, %d fetched\n", hits, misses) }()
	}
	if *asJSON {
		err = rep.JSON(stdout)
	} else {
		err = rep.Text(stdout)
	}
	if err != nil {
		return fail(exitErr, "%v", err)
	}
	if *failAt > 0 && *quota > 0 && rep.Forecast.QuotaPct >= *failAt {
		_, _ = fmt.Fprintf(stderr, "gh-minutes: forecast %.0f%% of quota reaches --fail-at %.0f%%\n", rep.Forecast.QuotaPct, *failAt)
		return exitGate
	}
	return exitOK
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
