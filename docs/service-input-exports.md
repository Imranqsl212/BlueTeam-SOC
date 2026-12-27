# Read approved Docker and CloudTrail exports

[Русский](service-input-exports.ru.md) · [Connect a source](service-console.md) · [Cloudflare firewall snapshots](service-input-cloudflare.md)

Choose **Add Infrastructure**, the service, its environment and the export
format. Leave trusted request IDs off. Use **Sanitized JSONL** for a reviewed
snapshot (1–500 lines, up to 1 MiB). For ongoing input an operator can bind
a dedicated append-only file in the private `-service-inputs` configuration.
Grant the reader access only to the selected regular files. Use separate
files and source IDs per service. Example configuration on Linux follows.

```json
{
  "workspaces": ["svc-demo"],
  "inputs": [
    {"workspace":"svc-demo","service":"shop","environment":"lab","source":"containers","format":"docker","resource":"node-one","path":"/srv/exports/containers.jsonl"},
    {"workspace":"svc-demo","service":"shop","environment":"lab","source":"audit","format":"cloudtrail","resource":"account-one","path":"/srv/exports/audit.jsonl"}
  ]
}
```

The reader follows local files. It has no Docker or AWS integration to
authorize. Keep Docker sockets, daemon files and AWS credentials away from
Blue SOC. Export only approved fields at the producer before writing or
transmitting anything. Use UTF-8, one object per line, up to 64 KiB per row
and 64 distinct keys per parsed object. Omit names, session suffixes,
addresses, payloads, labels, URLs and free text.

## Prepare a snapshot locally

Work in an existing private directory containing one approved snapshot for
one service. If `bluesoc` is outside your executable path, substitute the
full path to the verified CLI in each command. Use `bin/bluesoc` from the
portable kit or `bluesoc-lite` from the VPS kit. On Linux and macOS, use a
directory owned by your account with mode `0700` and a regular file with mode
`0600`. Windows requires a local fixed drive and a protected, current-user-only
DACL on each file and its directory. Inherited permissions alone are
insufficient. The command never opens a database or contacts a producer.

Choose one review command. The examples use a POSIX shell.

```sh
bluesoc prepare-export -format docker -file "$PWD/containers.jsonl"
```

```sh
bluesoc prepare-export -format cloudtrail -file "$PWD/audit.json.gz"
```

The first pass writes nothing. Check `rows`, `kinds`, `repeated_rows` and the
omitted reference counts. CloudTrail `write_requests` counts explicit
`readOnly: false` flags and may overlap with `reported_errors`.
Replace `REVIEW_SHA256` below with the printed
`review_sha256`. Repeat **the same review command** with the two extra flags.
For example, after reviewing the CloudTrail file, run

```sh
bluesoc prepare-export -format cloudtrail -file "$PWD/audit.json.gz" \
  -out "$PWD/ready.jsonl" -confirm REVIEW_SHA256
```

Review the new private file and upload only `ready.jsonl` under the same
format. Output uses a new name on a filesystem with hard-link support.
Source files stay unchanged. A changed input or reference list requires
another review. Keep IDs private. Docker container IDs and CloudTrail event
UUIDs remain visible until ingestion.

- Select 1–500 records, each up to 64 KiB. The input limit is 4 MiB.
  CloudTrail accepts `.json` with a single `Records` array, or `.jsonl`.
  Either may end in `.gz` with one gzip member up to 8 MiB expanded.
- Docker needs `.jsonl`. The command preserves integer nanoseconds. It drops
  labels and reduces a structured log to its recognized JSON level.
  For CloudTrail, it replaces a present error code with `ErrorReported`,
  preserving only the error indication.
- A malformed or unsupported record, conflicting event IDs, or output above
  1 MiB stops the whole preparation. Select a smaller or corrected export.
  Identical reduced rows stay in order. The importer counts replays.

### Optional CloudTrail references

By default the command removes principal IDs and resource ARNs. Without a
resource reference, the single-resource cloud change signal cannot fire.
To keep selected references, add `-refs "$PWD/approved.json"` to **both**
commands for CloudTrail. The private list accepts either or both arrays of
1–64 distinct exact values, up to 64 KiB. This synthetic list matches the
CloudTrail fixture below.

```json
{"principal_ids":["AROATEST0000000000001"],"resource_arns":["arn:aws:iam::000000000000:role/example"]}
```

**Selected IDs and ARNs can identify people, accounts or resources.** Use
only approved values. They remain readable in the list and prepared file
and are sent on manual import. Blue SOC stores scoped references. Session
suffixes are removed. Only a single matching resource is eligible. With
multiple resources, all are omitted even if just one matches. Check
`multiple_resources_omitted`, `single_resource_omitted` and
`principal_id_omitted` before deciding.

Choose the reference list **before the first import**. Prepare from the
original approved export each time. Changing a stored observation by adding
an ARN to the same event UUID in the same source produces a conflict.
The original stays unchanged. Review the conflict with the service owner.

## Docker

Try this synthetic lifecycle record in a test workspace.

```json
{"Type":"container","Action":"start","Actor":{"ID":"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"},"time":1773140409,"timeNano":1773140409123456789}
```

Use the [Docker event format](https://docs.docker.com/reference/cli/docker/system/events/)
for `create`, `start`, `restart`, `stop`, `die` or `destroy`. Keep the full
64-character lowercase hexadecimal ID and the exact positive integer
[`timeNano`](https://pkg.go.dev/github.com/docker/docker/api/types/events#Message)
in Unix nanoseconds. Avoid floating-point conversion. Optional `time` must
match in whole seconds. An optional `Actor.Attributes.exitCode` on `die` is
a decimal string from 0 to 255. Distinct actions can describe one shutdown.
The daemon retains only 256 recent events for replay.

For a [log export](https://docs.docker.com/engine/logging/drivers/json-file/)
use an RFC3339 `time`, `stream` of `stdout` or `stderr`, and a string `log`
containing only a JSON level. The reader keeps `debug`, `info`, `warn`,
`error` or `fatal` and drops all message text. An exporter may add
`container_id` to connect logs to lifecycle records under the same resource.
Without it, only the configured resource is known. Identical cleaned logs
at the same time from one input collapse on replay. Never open the daemon's
own log files. [Timestamped CLI logs](https://docs.docker.com/reference/cli/docker/container/logs/)
need an export wrapper.

### Match two Docker exports

Use different source IDs for lifecycle events (`containers`) and structured
logs (`container-logs`). Keep the same workspace, service, environment and
resource alias. For the example above use `node-one`. A reviewed second
file can contain this synthetic log record.

```json
{"time":"2026-03-10T11:00:09.124Z","stream":"stdout","log":"{\"level\":\"info\"}","container_id":"00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"}
```

Review each input separately. Use `EVENTS_SHA256` for the first
`review_sha256` and `LOGS_SHA256` for the second.

```sh
bluesoc prepare-export -format docker -file "$PWD/containers.jsonl" &&
bluesoc prepare-export -format docker -file "$PWD/container-logs.jsonl"
```

If both match your approved scope, replace both placeholders and run

```sh
bluesoc prepare-export -format docker -file "$PWD/containers.jsonl" \
  -out "$PWD/containers-ready.jsonl" -confirm EVENTS_SHA256 &&
bluesoc prepare-export -format docker -file "$PWD/container-logs.jsonl" \
  -out "$PWD/container-logs-ready.jsonl" -confirm LOGS_SHA256
```

Import each prepared file into its own source. Filter by `container_ref`
in Log Explorer to find both observations. Without a full `container_id`
on a log, its container remains unknown even at the same timestamp.
A different ID has its own reference. Do not guess the stream or ID.

## CloudTrail

Try a synthetic operation with no identifying fields.

```json
{"eventVersion":"1.10","eventID":"07f46df8-e647-47fe-b001-000000000001","eventTime":"2026-03-10T11:00:10Z","eventCategory":"Management","eventSource":"iam.amazonaws.com","eventName":"UpdateRole","awsRegion":"us-east-1","userIdentity":{"type":"AssumedRole"},"readOnly":false}
```

From a selected [audit file](https://docs.aws.amazon.com/awscloudtrail/latest/userguide/cloudtrail-log-file-examples.html),
export one [Management record](https://docs.aws.amazon.com/awscloudtrail/latest/userguide/cloudtrail-event-reference-record-contents.html)
per line. For snapshots, `prepare-export` can extract `Records` locally.
This subset accepts 1.07–1.99 with a nonzero UUID, RFC3339 event time, AWS
service domain, alphanumeric action starting with an uppercase letter,
region and [identity type](https://docs.aws.amazon.com/awscloudtrail/latest/userguide/cloudtrail-event-reference-user-identity.html).
If present, `managementEvent` must be true. A top-level `errorCode` yields
`error_reported`. Otherwise the outcome is `unconfirmed`. A write request
alone cannot establish that a change took effect.

In an approved local export, a recognized [IAM user or role ID](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_identifiers.html)
can supply `actor_ref`. Sessions of one role share a reference. A single
supported `resources[].ARN` can supply `resource_ref`. Multiple resources
leave attribution open. References, including `container_ref`, are
pseudonyms scoped to workspace, service, environment and resource alias.
Limit access to them. They may link files with different source IDs.

## Check the result

In **Log Explorer** choose the service and 2026-03-10 11:00–11:01 UTC.
Find `container_start` and `cloud_management`, check their sources and
review the cleaned records. Reimport the same lines under the same source
to check duplicate counts. For a fresh observation use current times and a
new event ID. Compare [Docker](../internal/serviceinput/testdata/docker.jsonl)
and [CloudTrail](../internal/serviceinput/testdata/cloudtrail.jsonl)
synthetic local-file fixtures with the minimized entries. A quiet export
alone says nothing about its producer's health.
