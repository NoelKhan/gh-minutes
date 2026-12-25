package report

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/NoelKhan/gh-minutes/internal/workflow"
)

// Checks that tell you nothing: red whatever you push, or green whatever they find.
// Fixing one doesn't save its minutes, so these rules set Cost and leave Saving at 0.

var (
	// A check is a whole word of the command (`npm test`, `make test-cov`, `lint:css`), not part of a path or a flag.
	checkWord = regexp.MustCompile(`^(tests?|pytest|jest|vitest|unittest|phpunit|rspec|tox|nox|mocha|cypress|playwright|ctest|pre-commit|lint|super-linter|scan|eslint|stylelint|flake8|ruff|pylint|mypy|pyright|tsc|typecheck|type-check|bandit|safety|pip-audit|audit|trivy|snyk|semgrep|gosec|govulncheck|codeql|grype|gitleaks|shellcheck|hadolint|clippy|vet|staticcheck|golangci-lint|rubocop|spotbugs|phpstan|prettier|validate|verify)([:_-][a-z0-9:_-]*)?$`)
	// ... or a script named after one: ./run_tests.sh
	checkFile = regexp.MustCompile(`(^|[_-])(tests?|lint|audit)([_-][a-z0-9_-]*)?\.(sh|py|js|mjs|ts|ps1)$`)
	// A step called "Run functional tests" is a check whatever its script looks like; "Upload test report" isn't.
	checkName = regexp.MustCompile(`^((run|check|execute)\b.*\b(tests?|lint|linter|audit|scan)|tests?|lint|audit|type ?check)\b`)
	// Steps and actions around a check that aren't one.
	aroundCheck = regexp.MustCompile(`upload|report|summary|setup|init|teardown|timings|results?`)
	// Commands that often carry a check word as an argument: cleanup, lookups, the shell's own `test`.
	notACheck = regexp.MustCompile(`^(rm|kill|pkill|killall|mkdir|grep|egrep|rg|git|gh|echo|printf|cat|cp|mv|curl|wget|apt|apt-get|brew|pip|pip3|test|\[|\[\[|ls|find|diff|which|command|source|export|chmod|chown|psql|dropdb|createdb|sleep|tar|unzip|cd)(\s|$)|^(npm|pnpm|yarn)\s+(ci|i)\b|^(docker|podman|kubectl)\s+(compose\s+)?(build|rmi|kill|logs|cp|push|pull|tag|create|apply|wait|get)\b`)
	// Words that make the rest of the command something else, and flags that take a name.
	otherWork = regexp.MustCompile(`^(install|add|uninstall|delete|remove|rm|down|stop|destroy|prune)$`)
	fixes     = regexp.MustCompile(`\s--(fix|write)(\s|$)`)
	namesNext = regexp.MustCompile(`^(-[tpnfC]|--(name|tags?|file|project-name|namespace|context|directory|prefix))$`)
	prefixes  = regexp.MustCompile(`^(sudo|time|exec|xvfb-run|\w+=\S*|python[0-9.]*\s+-m)\s+`)
	swallows  = regexp.MustCompile(`^(.*?)\|\|\s*(true|:|exit\s+0|(?:\{\s*)?echo\b[^>|&]*)[\s;)}]*$`)
	comment   = regexp.MustCompile(`\s#.*$`)
	redirect  = regexp.MustCompile(`(?i)(?:^|[^0-9&])>>?\s*["']?([^\s"'|;&]+)|\btee\s+(?:-a\s+)?([^\s|;&]+)|\s(?:-o|-out|--out|--output(?:-?file)?|--junit-?xml|--report-path)[\s=]+["']?([^\s"'|;&]+)`)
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
	for i, s := range j.Steps {
		if s.ContinueOnError {
			id := strings.ToLower(s.ID)
			read := id != "" && (strings.Contains(j.Text, "steps."+id+".outcome") || strings.Contains(j.Text, "steps['"+id+"'].outcome"))
			if isCheck(s) && !read {
				out = append(out, label(s)+" (continue-on-error)")
			}
			continue
		}
		for _, line := range statements(s.Run) {
			m := swallows.FindStringSubmatch(line)
			if m != nil && !strings.Contains(m[2], "exit 1") && hasCheck(m[1]) && !reportRead(j, i, m[1]) {
				out = append(out, short(line))
			}
		}
	}
	return out
}

// statements joins continued lines and drops comments, and lines marked `# gh-minutes: ignore`.
func statements(run string) []string {
	var out []string
	open := "" // a line ending in || or && goes on in the next
	for _, l := range strings.Split(strings.ReplaceAll(strings.ReplaceAll(run, "\r", ""), "\\\n", " "), "\n") {
		l = strings.Join(strings.Fields(l), " ")
		if l == "" || strings.HasPrefix(l, "#") || strings.Contains(l, workflow.Ignore) {
			continue
		}
		l = open + comment.ReplaceAllString(l, "")
		if open = ""; strings.HasSuffix(l, "||") || strings.HasSuffix(l, "&&") {
			open = l + " "
			continue
		}
		out = append(out, l)
	}
	return out
}

func isCheck(s workflow.Step) bool {
	if s.Uses != "" {
		name, _, _ := strings.Cut(strings.ToLower(s.Uses), "@")
		return !aroundCheck.MatchString(name) && slices.ContainsFunc(strings.Split(name, "/"), checkWord.MatchString)
	}
	if name := strings.ToLower(s.Name); checkName.MatchString(name) && !aroundCheck.MatchString(name) {
		return true
	}
	return slices.ContainsFunc(statements(s.Run), hasCheck)
}

func hasCheck(line string) bool {
	if i := strings.LastIndex(strings.TrimRight(line, "; "), ";"); i >= 0 {
		line = line[i+1:]
	}
	return slices.ContainsFunc(chain.Split(line, -1), checks)
}

// checks reports whether one command runs a test, lint or scan.
func checks(cmd string) bool {
	cmd = strings.TrimLeft(cmd, " ({")
	for prefixes.MatchString(cmd) {
		cmd = prefixes.ReplaceAllString(cmd, "")
	}
	if notACheck.MatchString(strings.ToLower(cmd)) || fixes.MatchString(cmd) {
		return false
	}
	words := strings.Fields(cmd)
	for i, word := range words {
		if i > 0 && namesNext.MatchString(words[i-1]) {
			continue
		}
		word = strings.ToLower(strings.Trim(word, "\"'()"))
		if i == 0 {
			word = path.Base(word) // ./node_modules/.bin/eslint
		}
		if otherWork.MatchString(word) {
			return false
		}
		gradle := strings.HasPrefix(path.Base(words[0]), "gradle") && (strings.HasPrefix(word, "test") || strings.HasPrefix(word, "lint"))
		if checkWord.MatchString(word) || checkFile.MatchString(word) || word == "--check" || gradle {
			return true
		}
	}
	return false
}

// reportRead: the check writes a file that something after it names, so its result is probably judged there.
func reportRead(j *workflow.Job, at int, cmd string) bool {
	for _, m := range redirect.FindAllStringSubmatch(cmd, -1) {
		file := m[1] + m[2] + m[3]
		if file == "" || strings.HasPrefix(file, "/dev/") {
			continue
		}
		_, rest, _ := strings.Cut(strings.Join(statements(j.Steps[at].Run), "\n"), cmd)
		later := strings.Split(rest, "\n")
		for _, s := range j.Steps[at+1:] {
			later = append(later, statements(s.Run)...)
			if !strings.Contains(s.Uses, "upload-artifact") {
				later = append(later, s.With)
			}
		}
		for _, l := range later {
			if strings.Contains(l, file) && !strings.HasPrefix(l, "rm ") {
				return true
			}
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
		if w.Gone(c.job.Name) {
			continue
		}
		switch c.job.Conclusion {
		case "success", "failure", "timed_out", "startup_failure":
			// Re-running a job is not another push: only a run's last attempt counts, at the cost of them all.
			s := byName[c.job.Name]
			if i := slices.IndexFunc(s, func(o costed) bool { return o.run.ID == c.run.ID }); i >= 0 {
				sum := s[i].cost.Billed + c.cost.Billed
				if c.job.RunAttempt > s[i].job.RunAttempt {
					s[i] = c
				}
				s[i].cost.Billed = sum
				continue
			}
			byName[c.job.Name] = append(s, c)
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
		parts = append(parts, fmt.Sprintf("%s failed its last %d runs, since %s", name, len(streak), since.Format("2006-01-02")))
	}
	if len(parts) == 0 {
		return nil
	}
	f.Evidence = strings.Join(parts, "; ")
	return f
}
