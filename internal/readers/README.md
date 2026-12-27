# Local reader profiles v1

All seven readers consume operator-provided text, with one record per line. Only the original synthetic examples, such as the [Sysmon fixture](testdata/sysmon.jsonl), have been exercised. No service is contacted. These profiles cover specific projections, and broader exporter compatibility remains unverified.

| Format | Example | Observed behavior |
| --- | --- | --- |
| `sysmon` | [Windows process creation](testdata/sysmon.jsonl) | Two process starts, one GUID relationship, one match for the sample revision B. |
| `wazuh` | [Alert export](testdata/wazuh.jsonl) | One process start and a revision B match with separate event and alert timestamps. |
| `auth` | [Linux SSH log](testdata/auth.log) | One failed and one successful login. Use the event timeline or search. The example Windows rules do not create SSH incidents. |
| `zeek` | [Zeek conn](testdata/zeek.jsonl) | Two network observations, including an IPv6 row and nanosecond precision. |
| `suricata` | [EVE alerts](testdata/suricata.jsonl) | Two alert records with a shared flow ID and separate event IDs. |
| `cloudtrail` | [Management events](testdata/cloudtrail.jsonl) | Two API records with user and role identities. One carries an explicit error code. |
| `endpoint` | [Blue SOC process observation](testdata/endpoint.jsonl) | One schema-1 process start with an explicit host alias and process identity. The file is already exported. No host agent starts. |

For a restart and cursor check against an unpacked Lite executable, see [the connector test](../../docs/connector.md#check-an-unpacked-lite-binary-on-practice-files).

## Windows process creation

[Microsoft's Sysmon reference](https://learn.microsoft.com/en-us/sysinternals/downloads/sysmon#event-id-1-process-creation) describes Event ID 1 and process GUIDs. This reader expects a JSON projection of those fields. It accepts a root containing `System` and `EventData` directly or wrapped in `Event`. Binary EVTX and XML inputs are unsupported.

- Require `System.Provider.Name` equal to `Microsoft-Windows-Sysmon`, `System.EventID` equal to 1, and positive `System.EventRecordID`. IDs may be numbers or decimal strings. The source event ID combines a SHA-256 digest of `System.Computer` with the record number. Use a new source after a log reset that reuses record numbers.
- `System.Computer` supplies the host. `System.TimeCreated.SystemTime` supplies event time. The importer provides observation time.
- `EventData.Image` and optional `ParentImage` map directly to rule fields. `User` is optional. Required `ProcessGuid` and optional `ParentProcessGuid` become process identities after brace removal and lowercasing. The reader rejects all-zero GUIDs. PIDs remain in the original event only.

## Wazuh alert export

[Wazuh alert management](https://documentation.wazuh.com/current/user-manual/manager/alert-management.html) describes the manager's `alerts.json` output. This local profile accepts only a filtered JSONL export of decoded Sysmon creation alerts. The [Windows alert examples](https://documentation.wazuh.com/current/user-manual/capabilities/malware-detection/win-defender-logs-collection.html) illustrate the nested Windows representation. No live Wazuh version has been tested.

- Use the top-level string `id` as the external ID. Supply the alert's `timestamp` as observation time, including either a standard RFC3339 zone or a compact offset such as `+0200`.
- Read `data.win.system.providerName`, `eventID`, `computer` and `systemTime`. Apply the same provider and event-type requirements as above. The Windows system time determines event order.
- The same required and optional process fields appear in `data.win.eventdata` with camelCase names.

## Linux SSH

The auth profile accepts an RFC3339 timestamp, host and `sshd[pid]` or `sshd-session[pid]` message for an accepted or failed password or public-key login. It requires a username, IPv4 or IPv6 source, numeric port and `ssh2`. A failed attempt can include `invalid user`. Yearless syslog dates, journal JSON and other SSH messages are unsupported.

The output has product `linux`, kind `login`, string attributes `result`, `method`, `src_ip`, numeric `src_port` and `sshd_pid`, and boolean `invalid_user`. The process identity stays empty. The ID is derived from the source line's SHA-256. Byte-identical records collapse on retry, even if the source emitted two indistinguishable entries.

## Network observations

The network profiles accept TCP and UDP records with IPv4 or IPv6 addresses and numeric ports in the range 1–65535. Both map to `src_ip`, `dst_ip`, `src_port`, `dst_port` and lowercase `proto`. Use a separate source per sensor. A missing sensor name yields a logical host label of `observer:zeek` or `observer:suricata`. These labels represent observation points. Process and user identities remain empty. Connection rows and sensor alerts alone cannot prove successful data transfer.

- Zeek conn JSON maps `id.orig_h`, `id.resp_h`, `id.orig_p` and `id.resp_p` to the two endpoints. Supply `uid` as a short external ID, `conn_state` as a string and `ts` as nonnegative decimal Unix seconds with up to nine fractional digits. The reader preserves optional `service`, `orig_bytes` and `resp_bytes`. The optional `sensor` field labels the observer. Search for `network_connection`. Tab-separated logs are unsupported.
- Suricata EVE JSON accepts only `event_type` equal to `alert`. It reads `timestamp` with an RFC3339 zone or compact offset, optional string `host`, the `src_ip`, `dest_ip`, `src_port` and `dest_port` endpoints and the nested `alert` fields `action`, `signature`, `signature_id` and `severity`. The numeric `flow_id` becomes a decimal string to preserve large identifiers. Multiple alerts can describe one flow. The source line SHA-256 supplies the stable event ID. Search for `network_alert`. The original alerts are telemetry and do not trigger the demo Windows rules.

## CloudTrail management records

Supply one event per line. Extract individual objects from any `Records` array before import. Require `eventCategory` equal to `Management`, a UUID `eventID`, RFC3339 `eventTime`, `eventSource`, `eventName`, `awsRegion` and `userIdentity.type`. A supplied `managementEvent` must be true. The event UUID becomes the lowercase source ID. The service name supplies the logical host, and `userIdentity.userName` or `principalId` supplies the user when available. Search for `cloud_management`. Optional `sourceIPAddress`, `readOnly` and `errorCode` map to `source_address`, `read_only` and `error_code`. An absent error field gives no independent assurance of success.

## Local reader registry

The compiled registry in [manifest.go](manifest.go) binds each converter to an ID, version, package-relative fixture and a single `read:input` permission. `Manifests()` returns isolated copies. The converter only receives the provided text. The registry does not load extensions dynamically or sandbox native Go code. Review source changes before building.

To contribute a profile, add a parser, a synthetic sample and a manifest entry. Include mapping tests, malformed rows and any limits in this document. Run `go test ./internal/readers -run TestManifests` to exercise each sample through the importer and timeline, then run the full package suite.

## Provenance and limits

`Convert(format, data)` returns JSONL for [ingest.Read](../ingest/README.md). The caller sets workspace and source. Each event carries `reader`, the full source line as `original`, and its `original_sha256` without line terminators. The normal event hash covers the converted line. Treat these attributes as sensitive. Sanitized case exports omit them.

Use UTF-8 and time zones with up to nine fractional digits. Limits are 10,000 rows, 16 MiB per export and 256 KiB per row both before and after conversion. Preserving the source increases size. A malformed record rejects the conversion with a line number and leaves no partial output. Filter mixed streams to the selected profile before import.

Run `go test ./internal/readers` from the repository root to reproduce the mapping, ingest, matching, timeline, provenance and invalid-input checks.

## Incremental local file tail helper

`ReadTail(path, checkpoint)` is a **read-only local file helper** for bounded NDJSON polling. It is not wired into the application, does not ingest rows or maintain a service, and is not a live Wazuh, CloudTrail or other connector. Wazuh and CloudTrail live-source behavior remains unverified; current reader examples are synthetic offline files.

- Each call reads at most 1 MiB and returns at most 1,000 complete rows. Each row must be non-empty, valid JSON and no more than 256 KiB. Rows omit their newline.
- The checkpoint is an opaque base64url token binding the canonical path, OS device/inode identity, byte offset after the last complete row, and SHA-256 digest of that row. It is a cursor, not an event ID or proof of authenticity.
- A trailing line without a newline is not returned and does not advance the checkpoint. `TailBatch.Partial` reports that observed tail; after the source appends the rest and a newline, the next call rereads and returns the complete row. A deferred batch beyond the row/byte cap is available on a subsequent call with the returned checkpoint.
- Rotation/replacement, truncation, or a changed last-row anchor returns `ErrTailReset`. The caller must surface that condition and explicitly choose a reviewed new baseline; the helper never silently resets or repairs the file.
- The file identity implementation currently builds for macOS and Linux. Only macOS has been exercised; Windows support is not implemented.
- Persist the returned checkpoint atomically with the corresponding ingest commit. Saving it before ingest can lose rows; ingesting without saving it can replay rows, so downstream event IDs and deduplication still matter.

Focused offline checks:

```sh
GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test ./internal/readers
```

The helper tests use synthetic temporary files and have run on macOS only in this checkout. Linux execution and live-source behavior have not been verified.
