package report

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/NoelKhan/gh-minutes/internal/billing"
	"github.com/NoelKhan/gh-minutes/internal/fetch"
	"github.com/NoelKhan/gh-minutes/internal/model"
	"github.com/NoelKhan/gh-minutes/internal/workflow"
)

// Rule ids.
const (
	RuleNoCancel   = "no-cancel-in-progress"
	RuleNoPaths    = "no-paths-filter"
	RuleDependabot = "dependabot-full-matrix"
	RuleMacOS      = "macos-could-be-linux"
	RuleIdleCron   = "cron-on-idle-repo"
	RuleNoTimeout  = "no-timeout-minutes"

	RuleAlwaysRed     = "always-red"
	RuleHiddenFailure = "hidden-failure"
)

// Rules lists every rule with the fix it suggests.
var Rules = map[string]string{
	RuleNoCancel:   "add `concurrency: {group: ${{ github.workflow }}-${{ github.ref }}, cancel-in-progress: true}` so a new push cancels the run it replaces",
	RuleNoPaths:    "add `paths:` or `paths-ignore:` (for example '**/*.md', 'docs/**') to the push and pull_request triggers",
	RuleDependabot: "run one matrix leg on Dependabot PRs, e.g. `if: github.actor != 'dependabot[bot]' || matrix.<axis> == <one value>`",
	RuleMacOS:      "move the job to ubuntu-latest: none of its steps use Xcode, codesigning, Homebrew or other macOS-only tools",
	RuleIdleCron:   "drop the schedule or gate it on recent activity: the repo has had no push in 30 days",
	RuleNoTimeout:  "set `timeout-minutes:` (about 3x the typical duration); without it a hung job bills up to 360 minutes",

	RuleAlwaysRed:     "fix the check or remove it: while it is always red, a new problem looks the same as the old one",
	RuleHiddenFailure: "drop `|| true` or `continue-on-error`; if some failures are fine, save the result and fail on the ones that aren't",
}

// Finding is one rule hit with its estimated saving for the month.
type Finding struct {
	Rule     string   `json:"rule"`
	Repo     string   `json:"repo"`
	Workflow string   `json:"workflow"`
	Jobs     []string `json:"jobs,omitempty"`
	Saving   float64  `json:"estimated_saving_minutes"`
	Cost     float64  `json:"cost_minutes,omitempty"` // minutes spent on a check that tells you nothing
	Evidence string   `json:"evidence"`
	Fix      string   `json:"fix"`
}

const idleAfter = 30 * 24 * time.Hour

var (
	docsCommit = regexp.MustCompile(`^(docs|style)(\([^)]*\))?!?:`)
	macOnly    = regexp.MustCompile(`xcode|xcrun|swift|simctl|\bios\b|codesign|notary|notariz|cocoapods|pod install|fastlane|\bbrew\b|macos|darwin|\.dmg\b|\.pkg\b|\.app\b|testflight|keychain|\bmaui\b|tauri|electron-builder|\blipo\b|hdiutil|launchctl|osascript|homebrew`)
)

func wfPath(run model.Run) string {
	p, _, _ := strings.Cut(run.Path, "@")
	return p
}

func findings(data []*fetch.RepoData, all []costed, opt Options) []Finding {
	byRepo := map[*fetch.RepoData][]costed{}
	for _, c := range all {
		byRepo[c.repo] = append(byRepo[c.repo], c)
	}
	var out []Finding
	for _, d := range data {
		jobs := byRepo[d]
		runBilled := map[int64]float64{}
		for _, c := range jobs {
			runBilled[c.run.ID] += c.cost.Billed
		}
		paths := make([]string, 0, len(d.Workflows))
		for p := range d.Workflows {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			w := d.Workflows[p]
			var runs []model.Run
			for _, r := range d.Runs {
				if wfPath(r) == p {
					runs = append(runs, r)
				}
			}
			var wjobs []costed
			for _, c := range jobs {
				if wfPath(c.run) == p {
					wjobs = append(wjobs, c)
				}
			}
			add := func(f *Finding) {
				if f == nil {
					return
				}
				f.Repo, f.Workflow, f.Fix = d.Repo.FullName, p, Rules[f.Rule]
				f.Saving, f.Cost = round1(f.Saving), round1(f.Cost)
				out = append(out, *f)
			}
			add(ruleAlwaysRed(w, wjobs, d.Repo.DefaultBranch))
			add(ruleHiddenFailure(w, wjobs))
			if !d.Repo.Billed() {
				continue // nothing to save on free minutes
			}
			add(ruleNoCancel(w, runs, runBilled))
			add(ruleNoPaths(w, runs, runBilled))
			add(ruleDependabot(w, wjobs))
			add(ruleIdleCron(w, d.Repo, runs, runBilled, opt.Now))
			add(ruleNoTimeout(w, wjobs, opt.Mult))
			for _, f := range ruleMacOS(w, wjobs, opt.Mult) {
				add(f)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Saving != out[j].Saving {
			return out[i].Saving > out[j].Saving
		}
		if out[i].Cost != out[j].Cost {
			return out[i].Cost > out[j].Cost
		}
		return out[i].Repo+out[i].Workflow+out[i].Rule < out[j].Repo+out[j].Workflow+out[j].Rule
	})
	return out
}

func codeTriggers(w *workflow.Workflow) []string {
	var t []string
	for _, ev := range []string{"push", "pull_request"} {
		if tr, ok := w.On[ev]; ok && !tr.TagsOnly {
			t = append(t, ev)
		}
	}
	return t
}

// ruleNoCancel: a run is superseded when a newer run of the same workflow,
// event and branch starts before it ends. Cancelling at that moment would
// save the share of its minutes after the newer run started.
func ruleNoCancel(w *workflow.Workflow, runs []model.Run, billed map[int64]float64) *Finding {
	if len(codeTriggers(w)) == 0 || w.Cancels {
		return nil
	}
	for _, j := range w.Jobs {
		if j.Cancels {
			return nil
		}
	}
	groups := map[string][]model.Run{}
	for _, r := range runs {
		if (r.Event == "push" || r.Event == "pull_request") && r.Status == "completed" {
			k := r.Event + "\x00" + r.HeadBranch
			groups[k] = append(groups[k], r)
		}
	}
	f := &Finding{Rule: RuleNoCancel}
	n := 0
	for _, g := range groups {
		sort.Slice(g, func(i, j int) bool { return g[i].Start().Before(g[j].Start()) })
		for i := 0; i+1 < len(g); i++ {
			cur, next := g[i], g[i+1]
			span := cur.End().Sub(cur.Start())
			if span <= 0 || !next.Start().Before(cur.End()) || !next.Start().After(cur.Start()) {
				continue
			}
			frac := cur.End().Sub(next.Start()).Seconds() / span.Seconds()
			f.Saving += billed[cur.ID] * math.Min(frac, 1)
			n++
		}
	}
	f.Evidence = fmt.Sprintf("%d of %d push/PR runs were overtaken by a newer run on the same branch before they finished", n, countEvents(runs, "push", "pull_request"))
	return f
}

func countEvents(runs []model.Run, events ...string) int {
	n := 0
	for _, r := range runs {
		for _, e := range events {
			if r.Event == e {
				n++
			}
		}
	}
	return n
}

// ruleNoPaths: push/PR triggers with no path filter. The saving counted is a
// lower bound: runs whose head commit is a conventional `docs:` or `style:`
// commit, which a docs path filter would have skipped.
func ruleNoPaths(w *workflow.Workflow, runs []model.Run, billed map[int64]float64) *Finding {
	var open []string
	for _, ev := range codeTriggers(w) {
		if !w.On[ev].Paths {
			open = append(open, ev)
		}
	}
	if len(open) == 0 {
		return nil
	}
	f := &Finding{Rule: RuleNoPaths}
	n, total := 0, 0
	for _, r := range runs {
		if r.Event != "push" && r.Event != "pull_request" {
			continue
		}
		total++
		if r.HeadCommit != nil && docsCommit.MatchString(strings.ToLower(strings.TrimSpace(r.HeadCommit.Message))) {
			f.Saving += billed[r.ID]
			n++
		}
	}
	f.Evidence = fmt.Sprintf("%s run on every change; %d of %d runs were docs/style-only commits (lower bound)", strings.Join(open, " and "), n, total)
	return f
}

// ruleDependabot: Dependabot PRs that ran every matrix leg. Keeping one leg
// per job would save the rest.
func ruleDependabot(w *workflow.Workflow, jobs []costed) *Finding {
	for _, j := range w.Jobs {
		if strings.Contains(strings.ToLower(j.If+j.MatrixText), "dependabot") {
			return nil // already special-cased
		}
	}
	type key struct {
		run     int64
		attempt int
		base    string
	}
	legs := map[key][]float64{}
	runs := map[int64]bool{}
	for _, c := range jobs {
		if c.run.Trigger() != "dependabot" || c.cost.Billed == 0 {
			continue
		}
		k := key{c.run.ID, c.job.RunAttempt, model.BaseName(c.job.Name)}
		legs[k] = append(legs[k], c.cost.Billed)
		runs[c.run.ID] = true
	}
	f := &Finding{Rule: RuleDependabot}
	names := map[string]bool{}
	for k, l := range legs {
		if len(l) < 2 {
			continue
		}
		sum, lo := 0.0, math.Inf(1)
		for _, v := range l {
			sum += v
			lo = math.Min(lo, v)
		}
		f.Saving += sum - lo
		names[k.base] = true
	}
	if len(names) == 0 {
		return nil
	}
	f.Jobs = sortedKeys(names)
	f.Evidence = fmt.Sprintf("%s ran the full matrix", plural(len(runs), "Dependabot run"))
	return f
}

// ruleMacOS: hosted macOS jobs whose steps show nothing macOS-specific.
// Saving: the same minutes at the Linux multiplier.
func ruleMacOS(w *workflow.Workflow, jobs []costed, m billing.Multipliers) []*Finding {
	byJob := map[string]*Finding{}
	counts := map[string]int{}
	for _, c := range jobs {
		if c.cost.Runner.OS != billing.MacOS || c.cost.Billed == 0 {
			continue
		}
		wj := w.Match(c.job.Name)
		if wj == nil || wj.StepText == "" || macOnly.MatchString(wj.StepText) {
			continue
		}
		f := byJob[wj.Key]
		if f == nil {
			f = &Finding{Rule: RuleMacOS, Jobs: []string{wj.Key}}
			byJob[wj.Key] = f
		}
		f.Saving += c.cost.Billed - float64(c.cost.Raw)*m[billing.Linux]
		counts[wj.Key]++
	}
	var out []*Finding
	for _, k := range sortedKeys(byJob) {
		f := byJob[k]
		f.Evidence = fmt.Sprintf("%s billed at x%g; at Linux x%g they would cost %.0f%% less", plural(counts[k], "macOS job run"), m[billing.MacOS], m[billing.Linux], (1-m[billing.Linux]/m[billing.MacOS])*100)
		out = append(out, f)
	}
	return out
}

// ruleIdleCron: scheduled workflows in a repo nobody has pushed to for 30 days.
func ruleIdleCron(w *workflow.Workflow, repo model.Repo, runs []model.Run, billed map[int64]float64, now time.Time) *Finding {
	s, ok := w.On["schedule"]
	if !ok || repo.PushedAt.IsZero() || now.Sub(repo.PushedAt) < idleAfter {
		return nil
	}
	f := &Finding{Rule: RuleIdleCron}
	n := 0
	for _, r := range runs {
		if r.Event == "schedule" {
			f.Saving += billed[r.ID]
			n++
		}
	}
	f.Evidence = fmt.Sprintf("cron %s ran %d times; last push %s (%d days ago)", strings.Join(s.Crons, ", "), n,
		repo.PushedAt.Format("2006-01-02"), int(now.Sub(repo.PushedAt).Hours()/24))
	return f
}

// ruleNoTimeout: jobs without timeout-minutes. Saving: minutes of runaway
// runs beyond 3x the job's median (at least 5 samples, at least 10 minutes
// over), or anything that hit GitHub's 360-minute ceiling.
func ruleNoTimeout(w *workflow.Workflow, jobs []costed, m billing.Multipliers) *Finding {
	missing := map[string]*workflow.Job{}
	for k, j := range w.Jobs {
		if !j.Timeout && !strings.Contains(j.StepText, ".github/workflows/") && !strings.HasPrefix(j.StepText, "./") {
			missing[k] = j
		}
	}
	if len(missing) == 0 {
		return nil
	}
	samples := map[string][]costed{}
	for _, c := range jobs {
		if c.cost.Raw == 0 {
			continue
		}
		if wj := w.Match(c.job.Name); wj != nil && missing[wj.Key] != nil {
			samples[wj.Key] = append(samples[wj.Key], c)
		}
	}
	f := &Finding{Rule: RuleNoTimeout, Jobs: sortedKeys(missing)}
	runaways := 0
	for _, s := range samples {
		raws := make([]int, len(s))
		for i, c := range s {
			raws[i] = c.cost.Raw
		}
		med := median(raws)
		limit := int(math.Ceil(3 * med))
		for _, c := range s {
			over := c.cost.Raw - limit
			if (len(s) >= 5 && over >= 10) || c.cost.Raw >= 355 {
				if c.cost.Billed > 0 {
					f.Saving += float64(max(over, 0)) * m[c.cost.Runner.OS]
				}
				runaways++
			}
		}
	}
	f.Evidence = fmt.Sprintf("%s without timeout-minutes; %s this month", plural(len(missing), "job"), plural(runaways, "runaway run"))
	return f
}

func median(v []int) float64 {
	s := append([]int(nil), v...)
	sort.Ints(s)
	n := len(s)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return float64(s[n/2])
	}
	return float64(s[n/2-1]+s[n/2]) / 2
}

func sortedKeys[V any](m map[string]V) []string {
	k := make([]string, 0, len(m))
	for s := range m {
		k = append(k, s)
	}
	sort.Strings(k)
	return k
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
