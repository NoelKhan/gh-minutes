package billing

import (
	"testing"
	"time"

	"github.com/NoelKhan/gh-minutes/internal/model"
)

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func job(secs int, labels []string, group string) model.Job {
	return model.Job{Status: "completed", StartedAt: t0, CompletedAt: t0.Add(time.Duration(secs) * time.Second),
		Labels: labels, RunnerGroupName: group}
}

var private = model.Repo{FullName: "o/p", Private: true, Visibility: "private"}

func TestRoundsEachJobUpToTheMinute(t *testing.T) {
	cases := []struct{ secs, want int }{{0, 0}, {1, 1}, {59, 1}, {60, 1}, {61, 2}, {3599, 60}, {3601, 61}}
	for _, c := range cases {
		if got := RawMinutes(job(c.secs, nil, "")); got != c.want {
			t.Errorf("%ds: got %d, want %d", c.secs, got, c.want)
		}
	}
}

func TestUnfinishedOrSkippedJobsAreZero(t *testing.T) {
	j := job(120, nil, "")
	j.Status = "in_progress"
	if RawMinutes(j) != 0 {
		t.Error("in-progress job billed")
	}
	j = model.Job{Status: "completed", Conclusion: "skipped"}
	if RawMinutes(j) != 0 {
		t.Error("skipped job billed")
	}
	j = job(120, nil, "")
	j.CompletedAt = t0.Add(-time.Minute)
	if RawMinutes(j) != 0 {
		t.Error("negative duration billed")
	}
}

func TestMultipliersByRunnerOS(t *testing.T) {
	m := Default()
	run := model.Run{Event: "push"}
	cases := []struct {
		labels []string
		want   float64
	}{
		{[]string{"ubuntu-latest"}, 3},
		{[]string{"ubuntu-24.04-arm"}, 3},
		{[]string{"windows-2025"}, 6},
		{[]string{"macos-15"}, 30},
		{[]string{"macos-latest-xlarge"}, 30},
		{nil, 3}, // unknown labels count as Linux
	}
	for _, c := range cases {
		got := JobCost(job(150, c.labels, "GitHub Actions"), run, private, m)
		if got.Billed != c.want {
			t.Errorf("%v: billed %v, want %v", c.labels, got.Billed, c.want)
		}
	}
}

func TestFreeMinutes(t *testing.T) {
	m := Default()
	push := model.Run{Event: "push"}
	public := model.Repo{FullName: "o/pub", Visibility: "public"}
	if c := JobCost(job(600, []string{"macos-15"}, "GitHub Actions"), push, public, m); c.Billed != 0 || c.Free != "public repo" || c.Raw != 10 {
		t.Errorf("public repo: %+v", c)
	}
	if c := JobCost(job(600, []string{"self-hosted", "macOS"}, "Default"), push, private, m); c.Billed != 0 || c.Free != "self-hosted" {
		t.Errorf("self-hosted label: %+v", c)
	}
	if c := JobCost(job(600, []string{"my-runner"}, "build-farm"), push, private, m); c.Billed != 0 || !c.Runner.SelfHosted {
		t.Errorf("custom runner group: %+v", c)
	}
	dep := model.Run{Event: "dynamic", Path: "dynamic/dependabot/dependabot-updates"}
	if c := JobCost(job(600, []string{"ubuntu-latest"}, "GitHub Actions"), dep, private, m); c.Billed != 0 || c.Free != "dependabot updates" {
		t.Errorf("dependabot updates: %+v", c)
	}
	if c := JobCost(job(600, []string{"ubuntu-latest"}, "GitHub Actions"), push, model.Repo{Visibility: "internal"}, m); c.Billed != 10 {
		t.Errorf("internal repos are billed: %+v", c)
	}
}

func TestParseMultipliers(t *testing.T) {
	m, err := Parse("macos=5, windows=1.5")
	if err != nil || m[MacOS] != 5 || m[Windows] != 1.5 || m[Linux] != 1 {
		t.Fatalf("got %v %v", m, err)
	}
	if m.String() != "linux=1,macos=5,windows=1.5" {
		t.Error(m.String())
	}
	for _, bad := range []string{"macos", "solaris=2", "linux=-1", "linux=x"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
