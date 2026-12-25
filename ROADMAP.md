# Roadmap

## v1 (done)

Billed-minutes estimate, month-end forecast, tables by workflow, job, trigger and runner, six waste rules with savings and fixes, `--fail-at` gate, `--json`, SQLite cache, fixture record/replay.

## v1.1 (done)

`always-red` and `hidden-failure`: checks that tell you nothing, with what they cost.

## v2

- Releases with GoReleaser, so `gh extension install` gets precompiled binaries.
- Check the estimate against the real invoice through the billing API (needs the `user` scope).
- Larger-runner per-minute rates.
- Per-commit changed files, for an exact `no-paths-filter` saving instead of a lower bound.
- A scheduled-workflow example that runs `--fail-at` and opens an issue.
- HTML or Markdown output.
- A `windows-could-be-linux` rule.
- A reruns and flaky-attempts rule.
- Org-level quota across repos, with `--owner` as the default.
