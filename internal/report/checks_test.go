package report

import (
	"strings"
	"testing"
	"time"

	"github.com/NoelKhan/gh-minutes/internal/billing"
	"github.com/NoelKhan/gh-minutes/internal/model"
	"github.com/NoelKhan/gh-minutes/internal/workflow"
)

func parsed(t *testing.T, steps string) *workflow.Workflow {
	t.Helper()
	w, err := workflow.Parse("ci.yml", []byte("on: push\njobs:\n  scan:\n    runs-on: ubuntu-latest\n    steps:\n"+steps))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestHiddenFailure(t *testing.T) {
	for name, c := range map[string]struct {
		steps string
		want  bool
	}{
		"check || true":                  {"      - run: npm audit || true\n", true},
		"check || :":                     {"      - run: 'pytest -q || :'\n", true},
		"check || exit 0":                {"      - run: go vet ./... || exit 0\n", true},
		"check || echo":                  {"      - run: npm run lint || echo \"lint failed\"\n", true},
		"in a chain":                     {"      - run: npm ci && npm test || true\n", true},
		"continued line":                 {"      - run: |\n          bandit -r . \\\n            -lll || true\n", true},
		"piped check":                    {"      - run: npm audit --json | jq .metadata || true\n", true},
		"report nobody reads":            {"      - run: safety check --json > safety.json || true\n      - uses: actions/upload-artifact@v7\n        with: {path: safety.json}\n", true},
		"step continue-on-error":         {"      - run: pytest\n        continue-on-error: true\n", true},
		"action continue-on-error":       {"      - uses: aquasecurity/trivy-action@v1\n        continue-on-error: true\n", true},
		"plain check":                    {"      - run: npm audit\n", false},
		"cleanup":                        {"      - run: docker rm -f test-db || true\n", false},
		"grep for a test":                {"      - run: grep -r test . || true\n", false},
		"shell test":                     {"      - run: test -f x || true\n", false},
		"comment":                        {"      - run: |\n          # npm test || true\n          npm test\n", false},
		"report read later":              {"      - run: npm audit --json > audit.json || true\n      - run: python gate.py audit.json\n", false},
		"outcome read later":             {"      - id: t\n        run: pytest\n        continue-on-error: true\n      - if: steps.t.outcome == 'failure'\n        run: exit 1\n", false},
		"upload with continue-on-error":  {"      - uses: codecov/codecov-action@v5\n        continue-on-error: true\n", false},
		"experimental matrix expression": {"      - run: pytest\n        continue-on-error: ${{ matrix.experimental }}\n", false},
		"marked as meant":                {"      - run: npx hereby test || true # gh-minutes: ignore, only refreshes the baselines\n", false},
		"step marked as meant":           {"      - run: pytest\n        continue-on-error: true # gh-minutes: ignore\n", false},
		"check with a trailing comment":  {"      - run: npm test || true # flaky\n", true},
		"check word in a path":           {"      - run: bash copy.sh /logs/firewall/audit /tmp/test/audit || true\n", false},
		"upload of a test report":        {"      - name: Upload test report\n        run: ddog junit upload --tags test.type:x --tags test_session.name:y ./test/report\n        continue-on-error: true\n", false},
		"named test, unknown command":    {"      - name: Run functional tests\n        run: ./e2e.exe\n        continue-on-error: true\n", true},
		"test script":                    {"      - run: ./scripts/run_tests.sh || true\n", true},
		"local binary":                   {"      - run: ./node_modules/.bin/eslint . || true\n", true},
		"make target":                    {"      - run: make test-cov || exit 0\n", true},
		"module":                         {"      - run: python -m pytest || true\n", true},
		"check in a container":           {"      - run: docker compose run app pytest || true\n", true},
		"container cleanup":              {"      - run: docker compose rm -f test || true\n", false},
		"failure handled":                {"      - run: npm test || exit 1\n", false},
	} {
		f := ruleHiddenFailure(parsed(t, c.steps), nil)
		if (f != nil) != c.want {
			t.Errorf("%s: got %+v, want a finding: %v", name, f, c.want)
		}
	}
	w, err := workflow.Parse("ci.yml", []byte("on: push\njobs:\n  unit-test:\n    continue-on-error: true\n    steps:\n      - run: pytest\n"))
	if err != nil {
		t.Fatal(err)
	}
	if ruleHiddenFailure(w, nil) == nil {
		t.Error("job-level continue-on-error not found")
	}
}

func TestHiddenFailureCost(t *testing.T) {
	f := ruleHiddenFailure(parsed(t, "      - run: npm audit || true\n"), history("scan", "main", time.Hour, "success", "success"))
	if f == nil || f.Cost != 4 || f.Saving != 0 || !strings.Contains(f.Evidence, "npm audit || true") {
		t.Errorf("got %+v", f)
	}
}

func history(job, branch string, gap time.Duration, results ...string) []costed {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var out []costed
	for i, r := range results {
		start := at.Add(time.Duration(i) * gap)
		out = append(out, costed{
			run:  model.Run{ID: int64(i), Event: "push", HeadBranch: branch},
			job:  model.Job{Name: job, Conclusion: r, Status: "completed", StartedAt: start, CompletedAt: start.Add(time.Minute)},
			cost: billing.Cost{Raw: 2, Billed: 2},
		})
	}
	return out
}

func TestAlwaysRed(t *testing.T) {
	day := 24 * time.Hour
	red := func(n int) []string { return strings.Split(strings.Repeat("failure ", n-1)+"failure", " ") }
	pr := history("scan", "main", day, red(6)...)
	for i := range pr {
		pr[i].run.Event = "pull_request"
	}
	w := &workflow.Workflow{Jobs: map[string]*workflow.Job{"scan": {Key: "scan", Name: "scan"}, "t": {Key: "t", Name: "t"}}}
	for name, c := range map[string]struct {
		jobs []costed
		cost float64 // 0: no finding
	}{
		"five in a row":              {history("scan", "main", time.Hour, red(5)...), 10},
		"green before":               {history("scan", "main", day, append([]string{"success"}, red(6)...)...), 12},
		"cancelled runs don't count": {history("scan", "main", time.Hour, append(red(4), "cancelled", "skipped", "timed_out")...), 10},
		"three over two weeks":       {history("scan", "main", 7*day, red(3)...), 6},
		"four in a day":              {history("scan", "main", time.Hour, red(4)...), 0},
		"fixed since":                {history("scan", "main", day, append(red(6), "success")...), 0},
		"another branch":             {history("scan", "wip", day, red(6)...), 0},
		"pull requests":              {pr, 0},
		"no runs":                    {nil, 0},
		"job removed since":          {history("old scan", "main", day, red(6)...), 0},
	} {
		f := ruleAlwaysRed(w, c.jobs, "main")
		got := 0.0
		if f != nil {
			got = f.Cost
		}
		if got != c.cost {
			t.Errorf("%s: cost %v, want %v (%+v)", name, got, c.cost, f)
		}
	}
	// One broken matrix leg must not hide behind the green ones, and only it is named.
	f := ruleAlwaysRed(w, append(history("t (3.12)", "main", day, red(5)...), history("t (3.13)", "main", day, "success", "success")...), "main")
	if f == nil || len(f.Jobs) != 1 || f.Jobs[0] != "t (3.12)" {
		t.Errorf("matrix leg: %+v", f)
	}
}

// By hand from internal/demo: the nightly check fails 19 times at 3 minutes; the lint job hides `go vet`;
// the public site hides its lint too, at no cost.
func TestDemoChecks(t *testing.T) {
	r := demoReport(t)
	lint := 0.0
	for _, l := range r.ByJob {
		if strings.HasSuffix(l.Key, "lint") {
			lint += l.Billed
		}
	}
	for _, c := range []struct {
		rule, wf string
		cost     float64
	}{{RuleAlwaysRed, "nightly.yml", 57}, {RuleHiddenFailure, "ci.yml", lint}, {RuleHiddenFailure, "site.yml", 0}} {
		f := finding(r, c.rule, c.wf)
		if f == nil || f.Cost != c.cost || f.Saving != 0 {
			t.Errorf("%s on %s: got %+v, want cost %v and no saving", c.rule, c.wf, f, c.cost)
		}
	}
	if lint == 0 {
		t.Error("the demo's lint job has no minutes, so the cost check above proves nothing")
	}
}
