# Find a first contribution

Want a change you can make in one file? Start with the filename check in Go, the import guide in Markdown or the replay calendar in JavaScript. Each task includes a starting point, expected results and a command you can run from the repository root.

| Area | Task | Tools |
| --- | --- | --- |
| Detection | [#1](https://github.com/Imranqsl212/BlueTeam-SOC/issues/1) · [Test a parent filename that almost matches the rule](issues/01-parent-suffix.md) | Go |
| Training | [#2](https://github.com/Imranqsl212/BlueTeam-SOC/issues/2) · [Report misspelled keys in exercise expectations](issues/02-expectation-typos.md) | Go |
| Import | [#3](https://github.com/Imranqsl212/BlueTeam-SOC/issues/3) · [Identify the invalid field in an SSH login export](issues/03-import-diagnostics.md) | Go |
| Fleet | [#4](https://github.com/Imranqsl212/BlueTeam-SOC/issues/4) · [Show the bytes remaining for each Fleet label field](issues/04-fleet-label-bytes.md) | Node, React |
| Operations | [#5](https://github.com/Imranqsl212/BlueTeam-SOC/issues/5) · [Preserve exact event and ingestion times in the record panel](issues/05-evidence-timestamps.md) | Node, React |
| Rule writing | [#6](https://github.com/Imranqsl212/BlueTeam-SOC/issues/6) · [Add a three-row exercise with two allowed parent applications](issues/06-parent-alternatives.md) | JSONL, YAML, Go |
| Documentation | [#7](https://github.com/Imranqsl212/BlueTeam-SOC/issues/7) · [Explain why eleven input rows become ten events](issues/07-duplicate-guide.md) | Markdown, Go, Node |
| Replay | [#8](https://github.com/Imranqsl212/BlueTeam-SOC/issues/8) · [Test the UTC replay slider across a leap day](issues/08-leap-day.md) | Node |

## Before you start

1. Open the linked issue to check its current status and see whether someone is already working on it. The task title opens a local copy of the instructions.
2. Follow [the contribution guide](../../CONTRIBUTING.md) for setup. The Go commands assume the modules are cached. Client checks use Node.js 22.18 or later and the locked npm dependencies. Every task works with synthetic data, without a running collector, model or external account.
3. Run the focused check before editing. For a behavior change, add a case that fails first. In your pull request, explain what the example demonstrates and include the command and outcome. Keep real logs, personal details and credentials out of issues and patches. Follow [the reporting guide](../../SECURITY.md) for confidential concerns.

If you prefer writing your own exercise, the [print preview example](../contributing/README.md) shows how to pair a rule with matching and nonmatching rows.
