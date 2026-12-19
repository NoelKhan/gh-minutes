# Contributing

This project lives in the [Self-made](https://github.com/NoelKhan) monorepo, and this public repository is a copy of one folder. Pull requests are welcome here. Accepted changes are applied upstream in Self-made and synced back, so your commit may show up with a different hash.

Before opening a PR, run `bash ci/run.sh --fast`. It must pass: gofmt, go vet, shellcheck and `go test -race`. Tests must not need a network: use the fixture in `testdata/demo/` (regenerate it with `go test ./internal/demo -update && go test ./internal/report -update`). If you change a rule, hand-check its saving in `internal/report/report_test.go`.
