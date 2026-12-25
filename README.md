# gh-minutes

Where did your GitHub Actions minutes go, and will you run out before the month ends?

`gh-minutes` is a `gh` CLI extension (a Go binary) that reads your workflow runs and jobs through the GitHub API, applies GitHub's billing rules to estimate the minutes you were billed this month, forecasts the month-end total against your included quota, and points at the workflows wasting minutes, each with an estimated saving and the YAML fix. It also finds checks that tell you nothing: red on every run, or unable to fail.

## Why

The private-repo quota is small (2,000 minutes on Free, 3,000 on Pro), and GitHub's billing page shows a total, not the reason. The usual culprits are runs that a newer push should have cancelled, workflows that run on docs-only commits, macOS jobs that could run on Linux at a tenth of the price, and hung jobs that bill up to 6 hours. `gh-minutes` names them per workflow file, and `--fail-at` turns the forecast into a gate you can run on a schedule.

## Install

```bash
gh extension install NoelKhan/gh-minutes
```

Or build from source (Go 1.27+): `go build -o gh-minutes ./cmd/gh-minutes`. It reads your existing `gh` login and only sends GET requests.

## Quick start

```bash
gh minutes                          # the repo of the current checkout, this month
gh minutes --repo owner/name --month 2026-11
gh minutes --owner @me              # every repo you own
gh minutes --json > minutes.json
gh minutes --fail-at 90             # exit 3 if the forecast reaches 90% of the quota
gh minutes --quota 2000 --actual 812   # compare the estimate with your invoice
```

Other flags: `--top N` rows per table, `--multiplier linux=1,windows=2,macos=10`, `--cache FILE` / `--no-cache` (finished runs are cached in SQLite, so repeat runs are fast), `--record FILE` and `--fixtures FILE` to save and replay the API responses, `--now`, `--workers`, `--version`. Exit codes: 0 ok, 1 error, 2 usage, 3 gate tripped.

## What it reports

- Billed minutes against the quota, from each job's start and end time.
- Forecast at month end, two ways (linear over the month, and the last-7-day rate), with the day the quota runs out.
- Free minutes it left out: Dependabot updates and self-hosted runners.
- Tables by workflow, job, trigger and runner OS.
- Findings from six rules, each with an estimated saving this month and the fix:

| Rule                     | Flags                                                                    | Saving counted                                                                   |
| ------------------------ | ------------------------------------------------------------------------ | -------------------------------------------------------------------------------- |
| `no-cancel-in-progress`  | push/PR workflows with no `concurrency: cancel-in-progress`              | minutes of runs after a newer run of the same branch started                     |
| `no-paths-filter`        | push/PR triggers with no `paths` / `paths-ignore`                        | runs on `docs:` / `style:` commits (lower bound)                                 |
| `dependabot-full-matrix` | Dependabot PRs running every matrix leg                                  | all legs but one                                                                 |
| `macos-could-be-linux`   | macOS jobs with no Xcode, codesigning, Homebrew or other macOS-only step | the same minutes at the Linux rate                                               |
| `cron-on-idle-repo`      | scheduled workflows in a repo with no push for 30 days                   | every scheduled run                                                              |
| `no-timeout-minutes`     | jobs without `timeout-minutes`                                           | runaway runs beyond 3x the job's median, or runs that hit the 360-minute ceiling |

And two rules for checks that tell you nothing. Fixing one doesn't save its minutes, so the report lists what each one cost this month, apart from the savings:

| Rule             | Flags                                                                                                                   |
| ---------------- | ----------------------------------------------------------------------------------------------------------------------- |
| `always-red`     | jobs whose latest runs on the default branch all failed: 5 in a row, or 3 over at least two weeks                       |
| `hidden-failure` | a test, lint or scan that can't fail its job, because of `\|\| true` (or `exit 0`, `echo`) or `continue-on-error: true` |

`hidden-failure` skips cleanup commands, a report file that a later step reads, and a step whose `outcome` the job uses. If hiding a failure is what you want, say so beside it:

```yaml
- run: npx hereby test || true # gh-minutes: ignore, only refreshes the baselines
```

## Billing rules applied

Each job is rounded up to the next whole minute, then multiplied by the runner OS: Linux 1, Windows 2, macOS 10. Self-hosted runners and public repositories use no included minutes.

## Demo

The fixture in `testdata/demo/` is a made-up `acme` account. `gh-minutes --fixtures testdata/demo/api.json --now 2026-12-19T12:00:00Z --owner acme` prints (abridged):

```text
Billed minutes  2,330 of 3,000 included (78%)
Forecast        3,904.3 at month end (130% of quota): linear 3,904.3, last-7-day rate 3,842.5
                at the recent rate the quota runs out on 2026-12-25

Findings (estimated saving this month)
     324 min  macos-could-be-linux   .github/workflows/release.yml [build-mac]
     144 min  no-paths-filter        .github/workflows/ci.yml
     107 min  no-timeout-minutes     .github/workflows/ci.yml [test]
    94.5 min  no-cancel-in-progress  .github/workflows/ci.yml
      57 min  cron-on-idle-repo      .github/workflows/nightly.yml
      18 min  dependabot-full-matrix .github/workflows/ci.yml [test]
  total 744.5 min (rules can overlap, so this is an upper bound)

Checks that tell you nothing (minutes they cost this month)
     118 min  hidden-failure         acme/app/.github/workflows/ci.yml [lint]
      57 min  always-red             acme/old-tool/.github/workflows/nightly.yml [check]
       0 min  hidden-failure         acme/site/.github/workflows/site.yml [build]
```

The full output is in `testdata/demo/report.txt`.

## Architecture

```text
cmd/gh-minutes        flags, exit codes
internal/ghapi        read-only REST client on go-gh (your gh login), fixture record/replay
internal/fetch        repos -> runs for the month -> jobs and workflow files, in parallel
internal/cache        SQLite cache of finished runs and jobs
internal/billing      rounding, OS multipliers, free minutes
internal/workflow     workflow YAML parsing (triggers, concurrency, paths, matrix, timeouts)
internal/report       totals, forecast, the rules, text and JSON rendering
internal/demo         generates the demo fixture
```

## Honest limits

- It's an estimate. The jobs API gives wall-clock times, not billed minutes, so check it against your invoice with `--actual`. Reading the real invoice needs the billing API and the `user` scope.
- Larger runners are counted as standard Linux; their per-minute rates aren't applied.
- Dependabot-updates jobs and self-hosted runners are treated as free.
- The `no-paths-filter` saving is a lower bound: it only counts `docs:` and `style:` commits, not every commit a path filter would have skipped.
- Rule savings can overlap (a cancelled run can't also time out), so the total is an upper bound.
- `hidden-failure` reads the workflow text, so it can't tell a mistake from a choice. Tried on 394 workflow files from 24 large open-source projects, it flagged 15 steps or jobs; six of them run a test on purpose just to produce a file. It also misses checks it has no name for, and scripts that hide a failure inside.
- `always-red` only sees the month's runs, and only in private repos: jobs aren't fetched for public ones.
- Rule hits with no measured saving this month are counted in the text and listed in full in the JSON.

## Development

`bash ci/run.sh --fast` runs gofmt, go vet, shellcheck, the build and `go test -race`. The full run adds an e2e stage on the fixture and an optional live, read-only stage on a real repo (`GH_MINUTES_REPO`, skipped without a gh login or with `GH_MINUTES_LIVE=0`). See [CONTRIBUTING.md](CONTRIBUTING.md) and [ROADMAP.md](ROADMAP.md).

MIT licensed.
