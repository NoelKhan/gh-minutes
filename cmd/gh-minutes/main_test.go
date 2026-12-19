package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

var fixture = filepath.Join("..", "..", "testdata", "demo", "api.json")

func runCLI(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestJSONFromFixtures(t *testing.T) {
	code, out, errs := runCLI("--fixtures", fixture, "--now", "2026-12-19T12:00:00Z", "--owner", "acme", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	var r struct {
		Totals struct {
			Billed float64 `json:"billed_minutes"`
		}
		Findings []struct{ Rule string }
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.Totals.Billed != 2330 || len(r.Findings) != 6 {
		t.Errorf("billed %v findings %d", r.Totals.Billed, len(r.Findings))
	}
}

func TestGate(t *testing.T) {
	base := []string{"--fixtures", fixture, "--now", "2026-12-19T12:00:00Z", "--repo", "acme/app,acme/old-tool"}
	if code, _, errs := runCLI(append(base, "--fail-at", "90")...); code != exitGate || !strings.Contains(errs, "reaches --fail-at 90%") {
		t.Errorf("gate at 90%%: exit %d %s", code, errs)
	}
	if code, _, _ := runCLI(append(base, "--fail-at", "90", "--quota", "50000")...); code != exitOK {
		t.Errorf("gate with a large quota: exit %d", code)
	}
}

func TestPastMonthAndInvoice(t *testing.T) {
	code, out, errs := runCLI("--fixtures", fixture, "--now", "2027-01-05T00:00:00Z", "--month", "2026-12", "--repo", "acme/app", "--actual", "2300")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	for _, want := range []string{"Month complete", "Invoice check   estimate 2,273 vs actual 2,300: -1.2%"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"--month", "2026-13"},
		{"--now", "yesterday"},
		{"--multiplier", "macos"},
		{"--now", "2026-12-19T12:00:00Z", "--month", "2027-01"},
		{"--fixtures", fixture, "--record", "x.json"},
		{"stray"},
		{"--nope"},
	} {
		if code, _, _ := runCLI(args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
	if code, out, _ := runCLI("--version"); code != 0 || !strings.HasPrefix(out, "gh-minutes ") {
		t.Errorf("version: %d %q", code, out)
	}
	if code, _, _ := runCLI("--fixtures", fixture, "--repo", "acme/missing", "--now", "2026-12-19T12:00:00Z"); code != exitErr {
		t.Errorf("unknown repo: exit %d", code)
	}
}
