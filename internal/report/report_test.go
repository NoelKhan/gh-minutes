package report

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NoelKhan/gh-minutes/internal/billing"
	"github.com/NoelKhan/gh-minutes/internal/cache"
	"github.com/NoelKhan/gh-minutes/internal/demo"
	"github.com/NoelKhan/gh-minutes/internal/fetch"
	"github.com/NoelKhan/gh-minutes/internal/ghapi"
	"github.com/NoelKhan/gh-minutes/internal/model"
	"github.com/NoelKhan/gh-minutes/internal/workflow"
)

var update = flag.Bool("update", false, "rewrite golden files")

func demoReport(t *testing.T) *Report {
	t.Helper()
	c := &cache.Client{Inner: ghapi.NewFixture(demo.Fixture())}
	var data []*fetch.RepoData
	for _, r := range []string{"acme/app", "acme/old-tool", "acme/site"} {
		d, err := fetch.Repo(c, r, fetch.Options{From: demo.Month, To: demo.Month.AddDate(0, 1, 0), Workers: 4})
		if err != nil {
			t.Fatal(err)
		}
		data = append(data, d)
	}
	return Build(data, Options{Month: demo.Month, Now: demo.Now, Quota: 3000, Mult: billing.Default(), Top: 8})
}

func finding(r *Report, rule, wf string) *Finding {
	for i := range r.Findings {
		if r.Findings[i].Rule == rule && strings.HasSuffix(r.Findings[i].Workflow, wf) {
			return &r.Findings[i]
		}
	}
	return nil
}

// The demo numbers below are worked out by hand from internal/demo.
func TestDemoTotals(t *testing.T) {
	r := demoReport(t)
	// CI: 37 main pushes + 18 PR + 3 dependabot = 58 finished runs at 24 min
	// (6+6+2 Linux, 5 Windows x2), +119 extra for the hung 125-min test,
	// +2 for the lint of the run still in progress; iOS 2x20x10; release
	// 3x12x10; nightly 19x3.
	want := 58*24.0 + 119 + 2 + 400 + 360 + 57
	if r.Totals.Billed != want {
		t.Errorf("billed %v, want %v", r.Totals.Billed, want)
	}
	if r.Totals.Free["self-hosted"] != 37*8 || r.Totals.Free["dependabot updates"] != 6 {
		t.Errorf("free: %v", r.Totals.Free)
	}
	if len(r.Repos) != 3 || r.Repos[2].Visibility != "public" || r.Repos[2].Jobs != 0 || r.Repos[2].Runs != 3 {
		t.Errorf("repos: %+v", r.Repos)
	}
	trig := map[string]float64{}
	for _, l := range r.ByTrigger {
		trig[l.Key] = l.Billed
	}
	if trig["dependabot"] != 72 || trig["schedule"] != 57 || trig["pull_request"] != 18*24 {
		t.Errorf("by trigger: %v", trig)
	}
}

func TestDemoFindings(t *testing.T) {
	r := demoReport(t)
	cases := []struct {
		rule, wf string
		saving   float64
	}{
		{RuleMacOS, "release.yml", 3 * 12 * 9},
		{RuleNoPaths, "ci.yml", 6 * 24},           // six docs commits on main
		{RuleNoTimeout, "ci.yml", 125 - 18},       // median 6 -> limit 18
		{RuleNoCancel, "ci.yml", 9 * 24 * 0.4375}, // 140 s of a 320 s run overlap
		{RuleIdleCron, "nightly.yml", 57},
		{RuleDependabot, "ci.yml", 3 * 6},
	}
	for _, c := range cases {
		f := finding(r, c.rule, c.wf)
		if f == nil {
			t.Errorf("%s on %s: missing", c.rule, c.wf)
			continue
		}
		if f.Saving != c.saving {
			t.Errorf("%s on %s: saving %v, want %v", c.rule, c.wf, f.Saving, c.saving)
		}
		if f.Fix == "" || f.Evidence == "" {
			t.Errorf("%s: no fix/evidence", c.rule)
		}
	}
	for _, neg := range [][2]string{
		{RuleMacOS, "ios.yml"},         // uses xcodebuild
		{RuleMacOS, "e2e.yml"},         // self-hosted: free
		{RuleNoCancel, "ios.yml"},      // has cancel-in-progress
		{RuleNoPaths, "e2e.yml"},       // has paths-ignore
		{RuleNoCancel, "release.yml"},  // tag pushes only
		{RuleNoPaths, "release.yml"},   // tag pushes only
		{RuleNoTimeout, "nightly.yml"}, // has a timeout
		{RuleNoCancel, "site.yml"},     // public repo
	} {
		if f := finding(r, neg[0], neg[1]); f != nil {
			t.Errorf("unexpected %s on %s: %+v", neg[0], neg[1], f)
		}
	}
	for i := 1; i < len(r.Findings); i++ {
		if r.Findings[i].Saving > r.Findings[i-1].Saving {
			t.Fatal("findings not sorted by saving")
		}
	}
}

func TestDemoForecast(t *testing.T) {
	f := demoReport(t).Forecast
	if f.MonthToDate != 2330 || f.DaysElapsed != 18.5 || f.DaysInMonth != 31 {
		t.Fatalf("%+v", f)
	}
	if f.Linear != 3904.3 || f.Headline != f.Linear || f.CrossesOn != "2026-12-25" || f.QuotaPct != 130.1 {
		t.Errorf("%+v", f)
	}
	sum := 0.0
	for _, d := range f.Daily {
		sum += d
	}
	if sum < 2329.9 || sum > 2330.1 {
		t.Errorf("daily sums to %v", sum)
	}
}

func TestGoldenJSONAndText(t *testing.T) {
	r := demoReport(t)
	for _, g := range []struct {
		file  string
		write func(*bytes.Buffer) error
	}{
		{"report.json", func(b *bytes.Buffer) error { return r.JSON(b) }},
		{"report.txt", func(b *bytes.Buffer) error { return r.Text(b) }},
	} {
		var b bytes.Buffer
		if err := g.write(&b); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join("..", "..", "testdata", "demo", g.file)
		if *update {
			if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%v (go test ./internal/report -update)", err)
		}
		if !bytes.Equal(want, b.Bytes()) {
			t.Errorf("%s differs from golden; review and run go test ./internal/report -update", g.file)
		}
	}
	var back Report
	var b bytes.Buffer
	_ = r.JSON(&b)
	if err := json.Unmarshal(b.Bytes(), &back); err != nil || back.Totals.Billed != r.Totals.Billed {
		t.Errorf("JSON round trip: %v", err)
	}
}

func TestForecastEdges(t *testing.T) {
	month := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	mk := func(day int, billed float64) costed {
		return costed{run: model.Run{CreatedAt: month.AddDate(0, 0, day-1).Add(time.Hour)}, cost: billing.Cost{Billed: billed}}
	}
	// a finished month reports its actual total
	f := forecast([]costed{mk(1, 100), mk(28, 50)}, Options{Month: month, Now: month.AddDate(0, 2, 0), Quota: 100})
	if !f.Complete || f.Headline != 150 || f.QuotaPct != 150 || f.DaysInMonth != 28 || f.CrossesOn != "" {
		t.Errorf("complete: %+v", f)
	}
	// already over quota mid-month
	f = forecast([]costed{mk(1, 120)}, Options{Month: month, Now: month.AddDate(0, 0, 10), Quota: 100})
	if f.CrossesOn != "already" {
		t.Errorf("over: %+v", f)
	}
	// burst in the last week beats the linear projection
	f = forecast([]costed{mk(1, 10), mk(20, 300)}, Options{Month: month, Now: month.AddDate(0, 0, 21), Quota: 1000})
	if f.Recent <= f.Linear || f.Headline != f.Recent {
		t.Errorf("burst: %+v", f)
	}
	// first hour of the month: no divide by zero
	f = forecast(nil, Options{Month: month, Now: month, Quota: 1000})
	if f.Headline != 0 {
		t.Errorf("empty: %+v", f)
	}
}

func TestDependabotRuleSkipsHandledWorkflows(t *testing.T) {
	w, _ := workflow.Parse("ci.yml", []byte("on: pull_request\njobs:\n  t:\n    if: github.actor != 'dependabot[bot]'\n    runs-on: ubuntu-latest\n"))
	run := model.Run{ID: 1, Event: "pull_request", TriggeringActor: model.User{Login: model.Dependabot}}
	jobs := []costed{
		{run: run, job: model.Job{Name: "t (a)"}, cost: billing.Cost{Billed: 5}},
		{run: run, job: model.Job{Name: "t (b)"}, cost: billing.Cost{Billed: 5}},
	}
	if f := ruleDependabot(w, jobs); f != nil {
		t.Errorf("flagged a workflow that already skips Dependabot: %+v", f)
	}
}

func TestNum(t *testing.T) {
	for in, want := range map[float64]string{0: "0", 999: "999", 1000: "1,000", 1234567.5: "1,234,567.5", -2500: "-2,500"} {
		if got := num(in); got != want {
			t.Errorf("num(%v) = %q, want %q", in, got, want)
		}
	}
}
