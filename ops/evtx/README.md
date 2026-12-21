# Optional offline EVTX conversion

Use Python 3.11 with `evtx==0.18.0` from [the optional requirements](../requirements.txt). The converter reads a local regular file and publishes a new owner-only JSONL file. It never writes to the source file. Run from the repository root with an empty output directory.

```sh
.work/forensics/bin/python -I ops/evtx/fixture.py training.evtx
.work/forensics/bin/python -I ops/evtx/convert.py training.evtx training.jsonl
```

Open **Import** and choose the **Sysmon** reader for the generated JSONL file. Use a separate source per input snapshot. The example creates a single process start on `TRAINING-EVTX` matching both sample rules. Its parent GUID is an observation without a corresponding parent event.

The converter calls `PyEvtxParser.records_json()` on an in-memory copy, with one parsing thread and checksum validation. It expects intact version 3 logs made of a 4096-byte header and full 64 KiB chunks. It skips unrelated providers and event types and reports the skipped count. Corrupt logs, failed parsing, unsupported Sysmon process fields, duplicate record numbers and snapshots without a supported record fail the conversion. No sidecars, recovery scans, local log collection, network calls or live services are involved.

The [Sysmon projection](../../internal/readers/README.md) includes process GUIDs, user, image paths, host, UTC time and record ID. The additional `EVTX` object records the source snapshot SHA-256, parser version, record ID and SHA-256 of the parser's JSON string. It remains in the importer's `original` attribute. Fields such as command lines are excluded from this projection. Preserve the source evidence separately if authorized. Treat both files as sensitive.

## Limits and checks

The CLI accepts up to 128 chunks, 10,000 total records, 256 KiB per decoded JSON record and 4 MiB of output. Parsing runs in a child with an eight-second CPU limit and a 15-second wall timeout. Linux additionally requests a 512 MiB address space limit. The macOS run used no address space cap. These limits do not provide a complete isolation boundary. The CLI uses POSIX file handling and requires hard-link support in the destination directory. It rejects final-component input symlinks and existing output names.

```sh
.work/forensics/bin/python -I -m unittest discover -s ops/evtx
GOCACHE=$PWD/.work/go-cache GOPROXY=off go test ./ops/evtx
```

The Python suite generates an original single-record EVTX 3.1 file in memory. It verifies the native parser, exact [JSONL projection](testdata/projected.jsonl), malformed input and checksums, field validation and exclusive CLI output. The Go test consumes the same projection through `readers.Convert`, `ingest.Read` and the revision B evaluator. Tested on macOS arm64 with Python 3.11. Real Windows exports, template-heavy logs, multilanguage logs, multi-chunk examples and other platforms remain unverified.
