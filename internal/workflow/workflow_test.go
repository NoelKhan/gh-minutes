package workflow

import "testing"

const sample = `name: CI
on:
  push:
    branches: [main]
    paths-ignore: ['**/*.md']
  pull_request:
  schedule:
    - cron: '0 3 * * *'
    - cron: '0 15 * * 1'
concurrency:
  group: ci-${{ github.ref }}
  cancel-in-progress: ${{ github.ref != 'refs/heads/main' }}
jobs:
  test:
    name: Unit tests
    runs-on: ${{ matrix.os }}
    timeout-minutes: 15
    if: github.actor != 'dependabot[bot]'
    strategy:
      matrix:
        os: [ubuntu-latest, macos-latest, windows-latest]
        py: ['3.10', '3.12']
        exclude:
          - os: windows-latest
            py: '3.10'
        include:
          - os: ubuntu-latest
            py: '3.13'
    steps:
      - uses: actions/checkout@v7
      - run: Brew install foo
  dyn:
    runs-on: [self-hosted, linux]
    strategy:
      matrix: ${{ fromJSON(needs.plan.outputs.m) }}
    steps:
      - run: make
  call:
    uses: ./.github/workflows/reusable.yml
`

func TestParse(t *testing.T) {
	w, err := Parse(".github/workflows/ci.yml", []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if w.Name != "CI" || !w.Cancels {
		t.Errorf("name/cancels: %+v", w)
	}
	if !w.On["push"].Paths || w.On["pull_request"].Paths {
		t.Errorf("paths: %+v", w.On)
	}
	if got := w.On["schedule"].Crons; len(got) != 2 || got[0] != "0 3 * * *" {
		t.Errorf("crons: %v", got)
	}
	test := w.Jobs["test"]
	if test.Name != "Unit tests" || !test.Timeout || test.MatrixSize != 5 || test.If == "" {
		t.Errorf("test job: %+v", test)
	}
	if test.StepText == "" || test.StepText != "uses actions/checkout@v7 run brew install foo" {
		t.Errorf("step text: %q", test.StepText)
	}
	if w.Jobs["dyn"].MatrixSize != -1 || w.Jobs["dyn"].RunsOn != "self-hosted linux" {
		t.Errorf("dyn: %+v", w.Jobs["dyn"])
	}
	if w.Jobs["call"].StepText != "./.github/workflows/reusable.yml" {
		t.Errorf("call: %+v", w.Jobs["call"])
	}
}

func TestTriggerForms(t *testing.T) {
	for src, want := range map[string][]string{
		"on: push\njobs: {}":                       {"push"},
		"on: [push, pull_request]\njobs: {}":       {"push", "pull_request"},
		"on:\n  push:\n    tags: ['v*']\njobs: {}": {"push"},
		"on:\n  workflow_dispatch:\njobs: {}":      {"workflow_dispatch"},
	} {
		w, err := Parse("x.yml", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range want {
			if _, ok := w.On[ev]; !ok {
				t.Errorf("%q: missing %s", src, ev)
			}
		}
	}
	w, _ := Parse("x.yml", []byte("on:\n  push:\n    tags: ['v*']\njobs: {}"))
	if !w.On["push"].TagsOnly {
		t.Error("tag-only push not detected")
	}
	w, _ = Parse("x.yml", []byte("on: push\nconcurrency: ci\njobs: {}"))
	if w.Cancels {
		t.Error("a bare concurrency group does not cancel")
	}
}

func TestParseErrors(t *testing.T) {
	for _, bad := range []string{"", "- a\n- b", "on: [unclosed"} {
		if _, err := Parse("x.yml", []byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestMatch(t *testing.T) {
	w, _ := Parse("x.yml", []byte(`on: push
jobs:
  test:
    name: Unit tests
    runs-on: ubuntu-latest
  build:
    runs-on: ubuntu-latest
  e2e:
    name: e2e ${{ matrix.browser }}
    runs-on: ubuntu-latest
`))
	for name, key := range map[string]string{
		"Unit tests": "test", "Unit tests (3.12, ubuntu)": "test", "build": "build",
		"build / inner": "build", "e2e chromium": "e2e",
	} {
		j := w.Match(name)
		if j == nil || j.Key != key {
			t.Errorf("%q -> %v, want %s", name, j, key)
		}
	}
	if w.Match("deploy") != nil {
		t.Error("matched an unknown job")
	}
}

func TestMatchPicksTheMostLiteralName(t *testing.T) {
	w, err := Parse("ci.yml", []byte("on: push\njobs:\n  a: {name: 'Test ${{ matrix.v }}', steps: [{run: a}]}\n  b: {name: 'Test e2e ${{ matrix.v }}', steps: [{run: b}]}\n  c: {name: '${{ matrix.n }} checks', steps: [{run: c}]}\n"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ { // map order must not matter
		for name, key := range map[string]string{"Test 1": "a", "Test e2e 1": "b", "unit checks": "c", "b (1)": "b", "a / deploy": "a"} {
			if j := w.Match(name); j == nil || j.Key != key {
				t.Fatalf("%s: got %+v, want job %s", name, j, key)
			}
		}
	}
	if !w.Gone("old scan") || w.Gone("Test 1") {
		t.Error("Gone is wrong")
	}
	w.Jobs["d"] = &Job{Key: "d", Name: "${{ matrix.os }}"}
	if w.Gone("ubuntu-latest") || w.Match("ubuntu-latest") == nil {
		t.Error("a name that is only an expression can be anything")
	}
	w.Jobs["e"] = &Job{Key: "e", Name: "${{ matrix.arch }}"}
	if w.Gone("ubuntu-latest") || w.Match("ubuntu-latest") != nil {
		t.Error("two such names: not gone, but no telling which")
	}
}

func TestAliasedSteps(t *testing.T) {
	w, err := Parse("ci.yml", []byte("on: push\njobs:\n  a: {steps: &s [{run: npm test}]}\n  b: {steps: *s}\n  loop: &l {steps: [*l]}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if b := w.Jobs["b"]; len(b.Steps) != 1 || b.Steps[0].Run != "npm test" {
		t.Errorf("aliased steps not read: %+v", b)
	}
}
