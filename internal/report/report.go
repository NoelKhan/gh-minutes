// Package report turns fetched runs and jobs into the attribution tables, the
// month-end forecast and the rule findings.
package report

import (
	"math"
	"sort"
	"time"

	"github.com/NoelKhan/gh-minutes/internal/billing"
	"github.com/NoelKhan/gh-minutes/internal/fetch"
	"github.com/NoelKhan/gh-minutes/internal/model"
)

// Options controls a report.
type Options struct {
	Month  time.Time // first instant of the month, UTC
	Now    time.Time
	Quota  float64
	Mult   billing.Multipliers
	Top    int     // rows per table in text output (JSON has all)
	Actual float64 // billed minutes from the invoice, 0 if unknown
}

// Line is one attribution row.
type Line struct {
	Key    string  `json:"key"`
	Billed float64 `json:"billed_minutes"`
	Raw    int     `json:"raw_minutes"`
	Jobs   int     `json:"jobs"`
}

// RepoSummary is one repo's totals.
type RepoSummary struct {
	Name       string  `json:"name"`
	Visibility string  `json:"visibility"`
	Runs       int     `json:"runs"`
	Jobs       int     `json:"jobs"`
	Raw        int     `json:"raw_minutes"`
	Billed     float64 `json:"billed_minutes"`
}

// Totals are the headline numbers.
type Totals struct {
	Runs   int            `json:"runs"`
	Jobs   int            `json:"jobs"`
	Raw    int            `json:"raw_minutes"`
	Billed float64        `json:"billed_minutes"`
	Free   map[string]int `json:"free_raw_minutes"` // by reason
}

// Invoice compares the estimate with a real figure.
type Invoice struct {
	Actual   float64 `json:"actual_minutes"`
	Estimate float64 `json:"estimated_minutes"`
	ErrorPct float64 `json:"error_pct"`
}

// Report is the whole output; --json prints it as is.
type Report struct {
	Month       string        `json:"month"`
	AsOf        time.Time     `json:"as_of"`
	Quota       float64       `json:"quota_minutes"`
	Multipliers string        `json:"multipliers"`
	Repos       []RepoSummary `json:"repos"`
	Totals      Totals        `json:"totals"`
	ByWorkflow  []Line        `json:"by_workflow"`
	ByJob       []Line        `json:"by_job"`
	ByTrigger   []Line        `json:"by_trigger"`
	ByOS        []Line        `json:"by_runner"`
	Forecast    Forecast      `json:"forecast"`
	Findings    []Finding     `json:"findings"`
	Invoice     *Invoice      `json:"invoice,omitempty"`
	Warnings    []string      `json:"warnings,omitempty"`
	top         int
}

// costed is one job with its run, repo and cost.
type costed struct {
	repo *fetch.RepoData
	run  model.Run
	job  model.Job
	cost billing.Cost
}

// Build computes the report.
func Build(data []*fetch.RepoData, opt Options) *Report {
	r := &Report{
		Month:       opt.Month.Format("2006-01"),
		AsOf:        opt.Now.UTC(),
		Quota:       opt.Quota,
		Multipliers: opt.Mult.String(),
		Totals:      Totals{Free: map[string]int{}},
		top:         opt.Top,
	}
	var all []costed
	byWF, byJob, byTrig, byOS := agg{}, agg{}, agg{}, agg{}
	for _, d := range data {
		rs := RepoSummary{Name: d.Repo.FullName, Visibility: visibility(d.Repo), Runs: len(d.Runs)}
		for _, w := range d.Warnings {
			r.Warnings = append(r.Warnings, d.Repo.FullName+": "+w)
		}
		for _, run := range d.Runs {
			for _, j := range d.Jobs[run.ID] {
				c := billing.JobCost(j, run, d.Repo, opt.Mult)
				all = append(all, costed{d, run, j, c})
				rs.Jobs++
				rs.Raw += c.Raw
				rs.Billed += c.Billed
				if c.Free != "" {
					r.Totals.Free[c.Free] += c.Raw
				}
				if c.Raw == 0 {
					continue
				}
				prefix := ""
				if len(data) > 1 {
					prefix = d.Repo.FullName + " "
				}
				wf := prefix + workflowLabel(run)
				byWF.add(wf, c)
				byJob.add(wf+" / "+model.BaseName(j.Name), c)
				byTrig.add(run.Trigger(), c)
				os := c.Runner.OS
				if c.Runner.SelfHosted {
					os += " (self-hosted)"
				}
				byOS.add(os, c)
			}
		}
		r.Totals.Runs += rs.Runs
		r.Totals.Jobs += rs.Jobs
		r.Totals.Raw += rs.Raw
		r.Totals.Billed += rs.Billed
		rs.Billed = round1(rs.Billed)
		r.Repos = append(r.Repos, rs)
	}
	r.Totals.Billed = round1(r.Totals.Billed)
	r.ByWorkflow, r.ByJob, r.ByTrigger, r.ByOS = byWF.lines(), byJob.lines(), byTrig.lines(), byOS.lines()
	r.Forecast = forecast(all, opt)
	r.Findings = findings(data, all, opt)
	if opt.Actual > 0 {
		r.Invoice = &Invoice{Actual: opt.Actual, Estimate: r.Totals.Billed,
			ErrorPct: round1((r.Totals.Billed - opt.Actual) / opt.Actual * 100)}
	}
	return r
}

func visibility(r model.Repo) string {
	if r.Visibility != "" {
		return r.Visibility
	}
	if r.Private {
		return "private"
	}
	return "public"
}

func workflowLabel(run model.Run) string {
	if run.Name != "" {
		return run.Name
	}
	return run.Path
}

type agg map[string]*Line

func (a agg) add(key string, c billing.Cost) {
	l := a[key]
	if l == nil {
		l = &Line{Key: key}
		a[key] = l
	}
	l.Billed += c.Billed
	l.Raw += c.Raw
	l.Jobs++
}

func (a agg) lines() []Line {
	out := make([]Line, 0, len(a))
	for _, l := range a {
		l.Billed = round1(l.Billed)
		out = append(out, *l)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Billed != out[j].Billed {
			return out[i].Billed > out[j].Billed
		}
		if out[i].Raw != out[j].Raw {
			return out[i].Raw > out[j].Raw
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }
