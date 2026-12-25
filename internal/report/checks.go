package report

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/NoelKhan/gh-minutes/internal/model"
	"github.com/NoelKhan/gh-minutes/internal/workflow"
)

// Checks that tell you nothing: red whatever you push, or green whatever they find.
// Fixing one doesn't save its minutes, so these rules set Cost and leave Saving at 0.

var (
	// A check is a whole word of the command (`npm test`, `make test-cov`, `lint:css`), not part of a path or a flag.
	checkWord = regexp.MustCompile(`^(tests?|pytest|jest|vitest|unittest|lint|eslint|stylelint|flake8|ruff|pylint|mypy|pyright|tsc|typecheck|type-check|bandit|safety|pip-audit|audit|trivy|snyk|semgrep|gosec|govulncheck|codeql|grype|gitleaks|shellcheck|hadolint|clippy|vet|staticcheck|golangci-lint|rubocop|spotbugs|phpstan|prettier|validate|verify)([:_-][a-z0-9:_-]*)?$`)
	// ... or a script named after one: ./run_tests.sh
	checkFile = regexp.MustCompile(`(^|[_-])(tests?|lint|audit)([_-][a-z0-9_-]*)?\.(sh|py|js|mjs|ts|ps1)$`)
	// A step called "Run functional tests" is a check whatever its script looks like; "Upload test report" isn't.
	checkName = regexp.MustCompile(`^((run|check|execute)\b.*\b(tests?|lint|linter|audit|scan)|tests?|lint|audit|type ?check)\b`)
	// Commands that often carry a check word as an argument: cleanup, lookups, the shell's own `test`.
	notACheck = regexp.MustCompile(`^(sudo\s+)?(rm|kill|pkill|killall|mkdir|grep|egrep|rg|git|gh|echo|printf|cat|cp|mv|curl|wget|apt|apt-get|brew|pip|pip3|test|\[|\[\[|ls|find|diff|which|command|source|export|chmod|chown|psql|sleep|tar|unzip|cd)(\s|$)|^(npm|pnpm|yarn)\s+(ci|install|i)\b|^(docker|podman|kubectl)\s+(compose\s+)?(rm|rmi|stop|kill|down|logs|cp|push|pull|tag|network|volume|image|delete|create|apply|wait|get)\b`)
	swallows  = regexp.MustCompile(`^(.*?)\|\|\s*(true|:|exit\s+0|echo\b[^>|;&]*)\s*$`)
	comment   = regexp.MustCompile(`\s#\s.*$`)
	redirect  = regexp.MustCompile(`(?:^|[^0-9&])>>?\s*["']?([^\s"'|;&]+)|\btee\s+(?:-a\s+)?([^\s|;&]+)|(?:\s-o|\s--output(?:-file)?)[\s=]+["']?([^\s"'|;&]+)`)
	chain     = regexp.MustCompile(`&&|\|`)
)

// ruleHiddenFailure: a test, lint or scan whose failure can't fail its job.
func ruleHiddenFailure(w *workflow.Workflow, jobs []costed) *Finding {
	names := map[string]bool{}
	var where []string
	for _, key := range sortedKeys(w.Jobs) {
		j := w.Jobs[key]
		hidden := hiddenChecks(w, j)
		if len(hidden) > 0 {
			names[key] = true
			where = append(where, hidden...)
		}
	}
	if len(where) == 0 {
		return nil
	}
	f := &Finding{Rule: RuleHiddenFailure, Jobs: sortedKeys(names)}
	for _, c := range jobs {
		if wj := w.Match(c.job.Name); wj != nil && names[wj.Key] {
			f.Cost += c.cost.Billed
		}
	}
	more := ""
	if len(where) > 3 {
		more = fmt.Sprintf(" and %d more", len(where)-3)
		where = where[:3]
	}
	f.Evidence = "can't fail: " + strings.Join(where, "; ") + more
	return f
}

func hiddenChecks(w *workflow.Workflow, j *workflow.Job) []string {
	var out []string
	if j.ContinueOnError && !strings.Contains(w.Text, "needs."+strings.ToLower(j.Key)+".result") {
		for _, s := range j.Steps {
			if isCheck(s) {
				return []string{"every step of " + j.Key + " (job-level continue-on-error)"}
			}
		}
	}
	for _, s := range j.Steps {
		if s.ContinueOnError {
			read := s.ID != "" && strings.Contains(w.Text, "steps."+strings.ToLower(s.ID)+".outcome")
			if isCheck(s) && !read {
				out = append(out, label(s)+" (continue-on-error)")
			}
			continue
		}
		for _, line := range statements(s.Run) {
			m := swallows.FindStringSubmatch(line)
			if m != nil && hasCheck(m[1]) && !reportRead(j, m[1]) {
				out = append(out, short(line))
			}
		}
	}
	return out
}

// statements joins continued lines and drops comments, and lines marked `# gh-minutes: ignore`.
func statements(run string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(run, "\\\n", " "), "\n") {
		l = strings.Join(strings.Fields(l), " ")
		if l != "" && !strings.HasPrefix(l, "#") && !strings.Contains(l, workflow.Ignore) {
			out = append(out, comment.ReplaceAllString(l, ""))
		}
	}
	return out
}

func isCheck(s workflow.Step) bool {
	if s.Uses != "" {
		name, _, _ := strings.Cut(s.Uses, "@")
		return slices.ContainsFunc(strings.Split(strings.ToLower(name), "/"), checkWord.MatchString)
	}
	if checkName.MatchString(strings.ToLower(s.Name)) {
		return true
	}
	for _, l := range statements(s.Run) {
		if hasCheck(l) {
			return true
		}
	}
	return false
}

func hasCheck(line string) bool {
	if i := strings.LastIndex(line, ";"); i >= 0 {
		line = line[i+1:]
	}
	for _, cmd := range chain.Split(strings.ToLower(line), -1) {
		cmd = strings.TrimSpace(cmd)
		if notACheck.MatchString(cmd) {
			continue
		}
		for i, word := range strings.Fields(cmd) {
			word = strings.Trim(word, "\"'()")
			if i == 0 {
				word = path.Base(word) // ./node_modules/.bin/eslint
			}
			if checkWord.MatchString(word) || checkFile.MatchString(word) {
				return true
			}
		}
	}
	return false
}

// reportRead: the check writes a file that a later command names, so its result is probably judged there.
func reportRead(j *workflow.Job, cmd string) bool {
	for _, m := range redirect.FindAllStringSubmatch(cmd, -1) {
		file := m[1] + m[2] + m[3]
		if file == "" || strings.HasPrefix(file, "/dev/") {
			continue
		}
		n := 0
		for _, s := range j.Steps {
			n += strings.Count(s.Run, file)
		}
		if n > strings.Count(cmd, file) {
			return true
		}
	}
	return false
}

func label(s workflow.Step) string {
	switch {
	case s.Uses != "":
		return s.Uses
	case s.Name != "":
		return s.Name
	}
	return short(statements(s.Run)[0])
}

func short(s string) string {
	r := []rune(s)
	if len(r) <= 70 {
		return s
	}
	return string(r[:34]) + " … " + string(r[len(r)-33:])
}

// ruleAlwaysRed: jobs whose latest runs on the default branch all failed: 5 in a row, or 3 over two weeks
// (weekly checks). People stop reading a check like that, so a new problem looks the same as the old one.
func ruleAlwaysRed(w *workflow.Workflow, jobs []costed, branch string) *Finding {
	byName := map[string][]costed{}
	for _, c := range jobs {
		if c.run.HeadBranch != branch || strings.HasPrefix(c.run.Event, "pull_request") {
			continue
		}
		if w.Match(c.job.Name) == nil {
			continue // the job has been removed or renamed since
		}
		switch c.job.Conclusion {
		case "success", "failure", "timed_out", "startup_failure":
			byName[c.job.Name] = append(byName[c.job.Name], c)
		}
	}
	f := &Finding{Rule: RuleAlwaysRed}
	var parts []string
	for _, name := range sortedKeys(byName) {
		s := byName[name]
		sort.SliceStable(s, func(i, j int) bool { return s[i].job.StartedAt.Before(s[j].job.StartedAt) })
		first := len(s)
		for first > 0 && s[first-1].job.Conclusion != "success" {
			first--
		}
		streak := s[first:]
		if len(streak) < 3 {
			continue
		}
		since := streak[0].job.StartedAt
		if len(streak) < 5 && streak[len(streak)-1].job.StartedAt.Sub(since) < 14*24*time.Hour {
			continue
		}
		for _, c := range streak {
			f.Cost += c.cost.Billed
		}
		f.Jobs = append(f.Jobs, name)
		parts = append(parts, fmt.Sprintf("%s failed its last %d runs, since %s", model.BaseName(name), len(streak), since.Format("2006-01-02")))
	}
	if len(parts) == 0 {
		return nil
	}
	f.Evidence = strings.Join(parts, "; ")
	return f
}
