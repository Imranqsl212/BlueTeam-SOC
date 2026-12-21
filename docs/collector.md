# Optional local runtime sample

`soc-observe` emits one record of its own runtime health when explicitly requested. It writes a local queue for manual import, then exits. There is no background service, enrollment, network transport or remote control. Use it only on an authorized machine.

## What it reads

The operator supplies a host alias and a queue path. Choose a pseudonym such as `station-9`. The process reads its clock and Go runtime properties. The event is a UTC observation with product `soc-observe`, kind `collector_health`, the chosen alias, build OS and architecture, logical CPU count reported by the runtime, and this collector's own goroutine count and allocated heap bytes. The event ID is a SHA-256 digest of the canonical fields, including the timestamp.

The collector does not enumerate processes, discover the hostname or user, read system or application logs, inspect credentials, or launch subprocesses. No elevated privileges are needed. Use a private local directory you control with enough space for the queue and a temporary replacement. The collector reads its previous queue and writes that queue, a temporary file and an empty advisory lock file.

## Use

The following example shows an opt-in collection. Running the application or its tests does not trigger a sample. Build the binary from the repository root if needed.

```sh
go build -o bin/soc-observe ./cmd/soc-observe
bin/soc-observe -collect -host-alias station-9 -queue .data/observe/health.jsonl
bin/soc-observe -status -queue .data/observe/health.jsonl
```

- **Collect** appends one observation. The JSON report gives the record count, limit, last queued time and whether this call appended or encountered an exact duplicate. A new measurement at a later time gets a new ID.
- **Status** checks the queue without sampling. Zero records means no observation is available there. An old timestamp describes historical telemetry. The operator sets the expected observation interval. A fresh timestamp confirms only that one sample was recorded. Continuous coverage and endpoint activity monitoring are unsupported.
- **Import** the queue as **Blue SOC JSONL**, choose a source such as `health` and leave the default user blank. In **Search**, filter **Event kind** by `collector_health` or select the host. A health sample alone creates no export incident. For subsequent imports use **Append to this workspace** with the same source. Previously accepted lines keep their IDs and count as duplicates. New workspaces have independent deduplication.

## Queue behavior and removal

The queue works with Lite stopped. It never uploads or deletes records after import. A queue holds at most 256 records and 128 KiB. When full, verify the import, archive the file privately and choose another queue path. The collector refuses malformed or changed rows, a partial last line, a busy lock, and queue files accessible to group or other users. A failed operation returns nonzero. Inspect the error and retry after correcting the condition.

An append writes and syncs a private temporary file, then renames it over the validated queue. Cooperating writers use a nonblocking file lock. The lock is released on exit, including a process restart. The empty `.lock` file can remain in place. A forced interruption can leave an unused `.soc-observe-*` staging file. Keep the directory private. To uninstall, stop invoking the command and remove its binary, queue, lock file and any staging files after preserving needed evidence. Imported events remain in the Lite database.

## Verification scope

```sh
GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test ./cmd/soc-observe
```

Tests ran on macOS arm64 with injected synthetic values for both macOS and Linux. They covered explicit consent, successive invocations, retry accounting through `ingest.Read`, capacity, damaged records and lock contention. An in-process Lite handler accepted one synthetic event, counted its duplicate on append and returned exactly one result for a scoped search. The standalone command also cross-compiled for Linux amd64 with CGO disabled. Live collection, Linux execution, power-loss recovery and fleet operations have not been verified. This is a local manual-import tool without signed releases, device authentication or revocation.
