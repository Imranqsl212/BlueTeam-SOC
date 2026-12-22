# Contributing to Blue SOC

[Choose a first issue](docs/contribute/README.md) in Go, JavaScript, documentation or rule writing. Each task includes an example and a focused check.

Start with one decision an analyst needs to make. A small case with a known expected result is often enough to show what should change. Work in a fresh checkout under a private account. Use original synthetic data, disposable directories and loopback services. Keep access to real endpoints, provider accounts and production data out of contributor tests.

For a confidential concern, follow [private reporting instructions](SECURITY.md#reporting-a-concern). For routine reports, use the [bug](.github/ISSUE_TEMPLATE/bug.yml), [connector](.github/ISSUE_TEMPLATE/connector.yml) or [feature](.github/ISSUE_TEMPLATE/feature.yml) form. Give the component, version or commit, expected result and shortest safe reproduction. Include enough detail for someone else to repeat it with no account or private files. Read our [code of conduct](CODE_OF_CONDUCT.md) before participating.

## First check without a server

With Go and the required modules already cached, run these commands from the repository root.

```sh
GOPROXY=off go test -count=1 -run '^TestContributedCases$' ./docs/contributing
GOPROXY=off go test -count=1 -run '^TestManifests$' ./internal/readers
```

The [print preview exercise](docs/contributing/README.md) has three records. Only `job-2` should match. The third event lacks the parent evidence needed to decide. Work out your own positives and negatives before running a new rule. Keep the expected answers separate from the input.

For a reader, start with the [mapping and registry guide](internal/readers/README.md). State the read permission, fields retained, identity and time semantics. Cover a duplicate, a malformed row and a partial final line. Test recovery after replacement or restart when a source supports follow mode. A parser test demonstrates conversion. Record live source checks separately. Never upload a private export as a fixture.

## Check an application change

Follow the [quickstart](docs/quickstart/README.md) for compiler, CGO and Node requirements. Initial dependency installation with `make bootstrap` contacts package registries and replaces `node_modules`. Use it only where downloads are authorized. With dependencies installed, choose checks that exercise the change.

| Area | Command | What to examine |
| --- | --- | --- |
| Documentation | `node tests/release/docs-links.mjs` and `node tests/release/public-docs.mjs` | Local links, anchors, command examples and the English and Russian guides |
| Client | `npm run typecheck` and `node --test web/src/fleet/archive.test.mjs` for the archive picker | Use the corresponding focused test for other components. Check English and Russian labels, keyboard access and a narrow display. |
| Lite and shared packages | `make test` | Builds the embedded web client before root Go tests and runs the UI tests. |
| Full local verification | `make verify` | Adds formatting, type checks, local packaging and Chromium. Use a disposable checkout for generated files. Set `BROWSER_PATH` to the installed browser when needed. |
| Team | `make verify-team` | Requires PostgreSQL tools on the path and a non-root account. Creates a temporary cluster and runs verification and race checks. See the [Team guide](docs/team.md). |

A local model is optional. Keep it disabled for ordinary reviews. For provider changes use bounded synthetic replies and check cancellation, denial and budget handling. For endpoint changes, separate cross-compilation, installer checks, synthetic ingestion and actual delivery. Any sampling needs an explicitly authorized disposable guest and an exact selection. Never start host monitoring in an automated desktop test. See the [platform matrix](docs/PLATFORMS.md).

## Prepare a review

1. Reproduce the problem with a focused test. Record the failing assertion, then show the fix and a negative control. Report skipped or unavailable checks as **NOT_RUN**, with a reason.
2. Keep the [API description](docs/API.md), [typed client](web/src/api.ts) and [contract tests](tests/contract/api_test.go) aligned. Explain upgrade, recovery and rollback for persisted data changes. Use only a test copy for migrations.
3. Review new dependencies, licenses, notices and fixture provenance. A new sample or screenshot needs explicit review before it can enter the export inventory. Leave the checks in place and describe anything still blocked.
4. Review the diff for credentials, local paths, raw logs, databases, queues, caches, generated builds and identifying screenshots. Send only a short synthetic reproduction and reviewed results. Keep unrelated changes out of the patch.
