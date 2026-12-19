// Package billing applies GitHub's documented Actions billing rules to job
// timings:
//
//   - each job is rounded up to the next whole minute;
//   - hosted-runner minutes are multiplied by the runner OS: Linux 1,
//     Windows 2, macOS 10 (standard runners; larger runners are billed per
//     minute at their own rate and are counted as Linux here);
//   - self-hosted runners use no included minutes;
//   - public repositories use no included minutes.
//
// The jobs API reports wall-clock start and end times, not billed minutes,
// so the result is an estimate: compare it with your invoice (--actual).
package billing

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/NoelKhan/gh-minutes/internal/model"
)

// OS names.
const (
	Linux   = "linux"
	Windows = "windows"
	MacOS   = "macos"
)

// Multipliers maps runner OS to its minute multiplier.
type Multipliers map[string]float64

// Default is GitHub's documented multiplier table.
func Default() Multipliers { return Multipliers{Linux: 1, Windows: 2, MacOS: 10} }

// Parse reads "linux=1,windows=2,macos=10" over the defaults.
func Parse(s string) (Multipliers, error) {
	m := Default()
	if strings.TrimSpace(s) == "" {
		return m, nil
	}
	for _, part := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			return nil, fmt.Errorf("multiplier %q: want os=number", part)
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if k != Linux && k != Windows && k != MacOS {
			return nil, fmt.Errorf("multiplier %q: os must be linux, windows or macos", part)
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || f < 0 {
			return nil, fmt.Errorf("multiplier %q: bad number", part)
		}
		m[k] = f
	}
	return m, nil
}

// String renders the table in a stable order.
func (m Multipliers) String() string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%g", k, m[k])
	}
	return strings.Join(parts, ",")
}

// Runner describes where a job ran.
type Runner struct {
	OS         string
	SelfHosted bool
}

// RunnerOf infers the runner from the job's labels and runner group.
// Hosted runners are in the "GitHub Actions" group; anything else with a
// group, or a "self-hosted" label, is self-hosted.
func RunnerOf(j model.Job) Runner {
	r := Runner{OS: Linux}
	for _, l := range j.Labels {
		ll := strings.ToLower(l)
		switch {
		case ll == "self-hosted":
			r.SelfHosted = true
		case strings.Contains(ll, "windows"):
			r.OS = Windows
		case strings.Contains(ll, "macos") || ll == "macos" || strings.HasPrefix(ll, "osx"):
			r.OS = MacOS
		}
	}
	if g := j.RunnerGroupName; g != "" && g != "GitHub Actions" {
		r.SelfHosted = true
	}
	return r
}

// RawMinutes is the job's wall-clock time rounded up to a whole minute.
// Jobs that never started (skipped, queued, cancelled before start) are 0.
func RawMinutes(j model.Job) int {
	if j.Status != "completed" || j.StartedAt.IsZero() || j.CompletedAt.IsZero() {
		return 0
	}
	d := j.CompletedAt.Sub(j.StartedAt).Seconds()
	if d <= 0 {
		return 0
	}
	return int(math.Ceil(d / 60))
}

// Cost is one job's minutes under the billing rules.
type Cost struct {
	Runner Runner
	Raw    int     // rounded-up wall-clock minutes
	Billed float64 // minutes charged against the included quota
	Free   string  // why Billed is 0 despite Raw > 0, if it is
}

// JobCost applies the rules to a job of a run in a repo.
func JobCost(j model.Job, run model.Run, repo model.Repo, m Multipliers) Cost {
	c := Cost{Runner: RunnerOf(j), Raw: RawMinutes(j)}
	switch {
	case c.Raw == 0:
	case !repo.Billed():
		c.Free = "public repo"
	case c.Runner.SelfHosted:
		c.Free = "self-hosted"
	case run.IsDependabotUpdates():
		c.Free = "dependabot updates"
	default:
		c.Billed = float64(c.Raw) * m[c.Runner.OS]
	}
	return c
}
