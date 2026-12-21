# Optional offline artifact check

Use this command only with a reviewed local rule and a regular file you are authorized to inspect. Work on a private, read-only copy of evidence when filesystem access times matter. Keep provenance and the mapping from aliases to originals in your local case records.

The tool uses Python 3.11 and `yara-python==4.5.4` in a separate environment. The main application has no dependency on YARA. The following example was run from the project root using the provided synthetic classroom notice.

```sh
.work/forensics/bin/python -I ops/artifacts/match_file.py \
  --artifact ops/artifacts/example/synthetic.txt \
  --rule ops/artifacts/example/notice.yar \
  --host-alias training-host --evidence-id report-1 \
  --observed 2026-03-10T09:00:00Z
```

The example emits one JSONL record with `matched` set to true. A successful nonmatch emits false. A failed check exits nonzero without producing an event. Review the [example record](example/review.jsonl), or save stdout to a **new** private `.jsonl` file. Never redirect output to the artifact or rule. Choose **Import** and **Blue SOC JSONL**, then use **Search** with event kind `artifact_review`. YARA results are separate from the event detector.

- `--observed` is the analyst-supplied UTC observation time, with up to six fractional digits. It is not a claim about file creation or modification.
- Use aliases instead of hostnames, file paths or sensitive identifiers. The event records both aliases, the byte count, SHA-256 digests of the artifact and rule, the worker engine version and a Boolean match. Identical inputs and metadata produce the same event ID.
- No artifact bytes, matched strings, original paths or rule text are exported. Hashes can identify known files. A match only establishes that the selected literal was present under the rule's case settings.

## Scope and limits

The command accepts one nonempty artifact up to 512 KiB and one nonempty rule up to 8 KiB. It refuses final-path symlinks, non-regular files and changes detected while reading. Use trusted local directories. The command cannot determine authorization or guarantee that a filesystem is mounted locally.

[The example rule](example/notice.yar) illustrates the entire supported grammar. One named rule declares one printable ASCII literal of 6–128 characters, excluding double quotes and backslashes. Optional `nocase` permits case-insensitive comparison. The condition references that string alone. Includes, imported modules, regular expressions, comments and additional declarations are unsupported. The worker passes bytes to the matcher. There is no process-scanning, shell, artifact execution or network operation.

A separate Python process receives bounded bytes over standard input, with a temporary working directory, a minimal environment, closed extra descriptors and discarded output streams. A fixed exit code communicates the result. Limits include one second for matching, two CPU seconds and four wall-clock seconds for the child process. The worker caps file descriptors at 24, sets the process count limit to one and disables core dumps and regular file output. Linux additionally requests 128 MiB of data space and 256 MiB of address space. The macOS test environment refused memory limits, so the macOS worker relies on input bounds and timeouts with **no hard memory cap**.

These controls provide limited process isolation. They do not create an operating-system sandbox or revoke filesystem and network privileges. Run under a low-privilege account with trusted dependencies and reviewed rules. Arbitrary hostile files and rules are outside this tool's validation scope.

## Local verification

```sh
.work/forensics/bin/python -I -m unittest discover -s ops/artifacts
GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test ./ops/artifacts
```

Five Python tests passed on macOS arm64, covering benign match and nonmatch, stable output, input bounds, unsupported rule constructs, failure handling and the CLI. The timeout test simulates a failed worker. A Go test passed the generated fixture through Lite's JSONL importer and compared both digests. Linux execution and live analyst data were not tested.
