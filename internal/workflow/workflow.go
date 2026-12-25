// Package workflow reads the parts of a GitHub Actions workflow file the
// rules look at: triggers and their path filters, concurrency, and per job
// the runner, timeout, matrix, condition and step text.
package workflow

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Trigger is one entry under `on:`.
type Trigger struct {
	Paths    bool     // has paths or paths-ignore
	TagsOnly bool     // push filtered to tags only (no branch filter)
	Crons    []string // schedule triggers
}

// Workflow is a parsed workflow file.
type Workflow struct {
	Path    string
	Name    string
	On      map[string]Trigger
	Cancels bool // top-level concurrency with cancel-in-progress set
	Jobs    map[string]*Job
	Text    string // every value in the file, lower-cased, to see what refers to a step or job
}

// Job is one entry under `jobs:`.
type Job struct {
	Key        string
	Name       string
	RunsOn     string // flattened runs-on value(s)
	Timeout    bool   // timeout-minutes set
	Cancels    bool   // job-level concurrency with cancel-in-progress
	If         string
	MatrixSize int    // number of legs; 0 if no matrix, -1 if computed at run time
	MatrixText string // raw matrix YAML, for rules that grep it
	StepText   string // all run/uses/with text, lower-cased

	ContinueOnError bool // set to a literal true
	Steps           []Step
	Text            string // every value in the job, lower-cased
}

// Ignore in a comment beside `|| true` or `continue-on-error: true` says the hidden failure is meant.
const Ignore = "gh-minutes: ignore"

// Step is one entry under a job's `steps:`.
type Step struct {
	ID, Name, Uses, Run, With string
	ContinueOnError           bool // set to a literal true
}

// Parse reads one workflow file.
func Parse(path string, data []byte) (*Workflow, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: not a mapping", path)
	}
	doc := root.Content[0]
	w := &Workflow{Path: path, On: map[string]Trigger{}, Jobs: map[string]*Job{}, Text: strings.ToLower(flatten(doc))}
	for k, v := range pairs(doc) {
		switch k {
		case "name":
			w.Name = v.Value
		case "on", "true": // yaml 1.1 readers turn a bare `on` into true
			w.On = parseOn(v)
		case "concurrency":
			w.Cancels = cancels(v)
		case "jobs":
			for key, jn := range pairs(v) {
				w.Jobs[key] = parseJob(key, jn)
			}
		}
	}
	return w, nil
}

// deref follows an alias (`steps: *shared`).
func deref(n *yaml.Node) *yaml.Node {
	if n != nil && n.Kind == yaml.AliasNode {
		return n.Alias
	}
	return n
}

// pairs iterates a mapping node's key/value pairs.
func pairs(n *yaml.Node) func(func(string, *yaml.Node) bool) {
	n = deref(n)
	return func(yield func(string, *yaml.Node) bool) {
		if n == nil || n.Kind != yaml.MappingNode {
			return
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			if !yield(n.Content[i].Value, n.Content[i+1]) {
				return
			}
		}
	}
}

func get(n *yaml.Node, key string) *yaml.Node {
	for k, v := range pairs(n) {
		if k == key {
			return v
		}
	}
	return nil
}

func parseOn(n *yaml.Node) map[string]Trigger {
	out := map[string]Trigger{}
	switch n.Kind {
	case yaml.ScalarNode:
		out[n.Value] = Trigger{}
	case yaml.SequenceNode:
		for _, e := range n.Content {
			out[e.Value] = Trigger{}
		}
	case yaml.MappingNode:
		for ev, cfg := range pairs(n) {
			t := Trigger{}
			if get(cfg, "paths") != nil || get(cfg, "paths-ignore") != nil {
				t.Paths = true
			}
			if ev == "push" && (get(cfg, "tags") != nil || get(cfg, "tags-ignore") != nil) &&
				get(cfg, "branches") == nil && get(cfg, "branches-ignore") == nil {
				t.TagsOnly = true
			}
			if ev == "schedule" && cfg.Kind == yaml.SequenceNode {
				for _, e := range cfg.Content {
					if c := get(e, "cron"); c != nil {
						t.Crons = append(t.Crons, c.Value)
					}
				}
			}
			out[ev] = t
		}
	}
	return out
}

func cancels(n *yaml.Node) bool {
	if n == nil || n.Kind != yaml.MappingNode {
		return false // a bare group string queues but never cancels
	}
	c := get(n, "cancel-in-progress")
	if c == nil {
		return false
	}
	return c.Value != "false" // true, or an expression: assume it cancels where it matters
}

// runText applies an ignore comment beside `run:`, which YAML would drop: to its one line, or to the whole block.
func runText(n *yaml.Node) string {
	if n != nil && strings.Contains(n.LineComment, Ignore) {
		if strings.Contains(n.Value, "\n") {
			return ""
		}
		return n.Value + " # " + Ignore
	}
	return flatten(n)
}

func continues(n *yaml.Node) bool {
	c := get(n, "continue-on-error")
	return c != nil && strings.EqualFold(c.Value, "true") && !strings.Contains(c.LineComment, Ignore)
}

func flatten(n *yaml.Node) string {
	if n == nil {
		return ""
	}
	if a := deref(n); a.Kind == yaml.ScalarNode {
		n = a // aliased lists and maps stay unexpanded: they can nest without end
	}
	switch n.Kind {
	case yaml.ScalarNode:
		return n.Value
	default:
		var parts []string
		for _, c := range n.Content {
			if s := flatten(c); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, " ")
	}
}

func parseJob(key string, n *yaml.Node) *Job {
	j := &Job{Key: key, Name: key}
	if v := get(n, "name"); v != nil {
		j.Name = v.Value
	}
	j.RunsOn = flatten(get(n, "runs-on"))
	j.Timeout = get(n, "timeout-minutes") != nil
	j.Cancels = cancels(get(n, "concurrency"))
	j.ContinueOnError = continues(n)
	if v := get(n, "if"); v != nil {
		j.If = v.Value
	}
	if s := get(n, "strategy"); s != nil {
		if m := get(s, "matrix"); m != nil {
			j.MatrixSize = matrixSize(m)
			if b, err := yaml.Marshal(m); err == nil {
				j.MatrixText = string(b)
			}
		}
	}
	j.Text = strings.ToLower(flatten(n))
	if steps := deref(get(n, "steps")); steps != nil {
		j.StepText = strings.ToLower(flatten(steps))
		for _, s := range steps.Content {
			j.Steps = append(j.Steps, Step{
				ID: flatten(get(s, "id")), Name: flatten(get(s, "name")), Uses: flatten(get(s, "uses")), Run: runText(deref(get(s, "run"))),
				With:            flatten(get(s, "with")),
				ContinueOnError: continues(s),
			})
		}
	}
	if uses := get(n, "uses"); uses != nil { // reusable workflow call
		j.StepText = strings.ToLower(uses.Value)
	}
	return j
}

// matrixSize counts legs: the product of the list axes, plus include entries
// that add a leg, minus excludes. -1 when the matrix comes from an expression.
func matrixSize(m *yaml.Node) int {
	if m.Kind == yaml.ScalarNode {
		return -1
	}
	size, axes, include, exclude := 1, 0, 0, 0
	for k, v := range pairs(m) {
		switch {
		case k == "include" && v.Kind == yaml.SequenceNode:
			include = len(v.Content)
		case k == "exclude" && v.Kind == yaml.SequenceNode:
			exclude = len(v.Content)
		case v.Kind == yaml.SequenceNode:
			size *= len(v.Content)
			axes++
		case v.Kind == yaml.ScalarNode && strings.Contains(v.Value, "${{"):
			return -1
		}
	}
	if axes == 0 {
		return include
	}
	n := size - exclude
	if n < 1 {
		n = 1
	}
	return n
}

var expression = regexp.MustCompile(`\$\{\{.*?\}\}`)

// Match finds the workflow job a run's job (by display name) came from: an exact name first, then the
// name with the most literal text around its expressions, matrix legs ("test (1.27)") and reusable
// workflow calls ("deploy / push") included.
func (w *Workflow) Match(jobName string) *Job {
	j, _ := w.match(jobName)
	return j
}

// Gone reports that no job in the file can have produced this name: it was removed or renamed.
func (w *Workflow) Gone(jobName string) bool {
	j, unsure := w.match(jobName)
	return j == nil && !unsure
}

func (w *Workflow) match(jobName string) (best *Job, unsure bool) {
	keys := make([]string, 0, len(w.Jobs))
	for k := range w.Jobs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if j := w.Jobs[k]; j.Name == jobName || j.Key == jobName {
			return j, false
		}
	}
	most := -1
	for _, k := range keys {
		j := w.Jobs[k]
		for _, base := range []string{j.Name, j.Key} {
			parts := expression.Split(base, -1)
			literal := len(strings.TrimSpace(strings.Join(parts, "")))
			if literal < most || (literal == most && best == j) {
				continue
			}
			for i, p := range parts {
				parts[i] = regexp.QuoteMeta(p)
			}
			if ok, _ := regexp.MatchString(`^(?s:`+strings.Join(parts, ".*")+`)( \(.*\)| / .*)?$`, jobName); ok {
				unsure = literal == most // two jobs fit equally well
				best, most = j, literal
			}
		}
	}
	if unsure {
		return nil, true
	}
	return best, false
}
