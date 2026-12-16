# Contributing to Runwatch

First contribution? Try the [Docker demo](README.md), pick a screen, and tell us what was hard to understand. A clearer label, a reproducible bug report, or a test for an unusual workflow is a useful contribution.

## Find the right place

| You want to… | Start here |
| --- | --- |
| Report a problem or propose a feature | [Search issues](https://github.com/Affanmir/Runwatch/issues), then [open a report](https://github.com/Affanmir/Runwatch/issues/new/choose) |
| Change queue or runtime measurements | [Collector](github.go), [analysis](monitor.go), [tests](monitor_test.go) |
| Improve a chart or filter | [Dashboard source](web/src), [UI tests](web/tests) |
| Change persistence or notification behavior | [Storage](storage.go), [alert tests](alerts_test.go) |
| Improve Kubernetes support | [Helm chart](charts/runwatch), [render checks](charts/check.sh) |

For sensitive reports, follow the [security policy](SECURITY.md). Please read the [code of conduct](CODE_OF_CONDUCT.md) before participating.

## Work locally

Fork the repository and make a branch from `main`. Use Go 1.25.5 or later and Node.js 24. Run the commands below from the repository root. Build the frontend first because Go embeds the generated files.

```sh
(cd web && npm ci && npm test && npm run build)
go vet ./...
go test -race -count=1 -cover ./...
golangci-lint run ./...
```

CI uses golangci-lint v2.11.3. Database tests skip unless you set `RUNWATCH_TEST_DATABASE_URL` to a separate local PostgreSQL database. The test role needs permission to create and drop temporary schemas. CI uses PostgreSQL 17.

For chart changes, run `bash charts/check.sh` with Helm 3 and Mike Farah's yq v4. For container changes, run `docker build -t runwatch:local .`.

## Open a pull request

Keep the change focused and explain how another contributor can verify it. Include a regression test for a bug fix where possible. For interface changes, try a narrow screen and an empty result. Use generated workflows in screenshots and a local receiver for delivery tests. Keep private workflow details, tokens and webhook URLs out of commits, issues and logs.

Every change to `main` goes through a pull request. Update your branch, resolve conversations and wait for both `test` and `package`. The test summary reports overall Go statement coverage and coverage of changed Go lines.

## Release checklist for maintainers

1. Update the chart version and app version together in a pull request. Include release notes and test any migration against a disposable database.
2. After merging, wait for Runwatch CI on the exact main commit. Run **Publish Runwatch** from the Actions tab on `main`.
3. Verify the release archives and checksums, registry access, and the chart index. A successful release triggers **Project site** to refresh the index. You can rerun that workflow independently if the site update fails.
