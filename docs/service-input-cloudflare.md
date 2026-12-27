# Review a Cloudflare Logpush firewall export

[Русский](service-input-cloudflare.ru.md) · [Other offline formats](service-input-exports.md)

Import a **prepared local file for one service** to see which Cloudflare
products reported a decision and when. This path needs an existing
authorized export. Blue SOC does not contact Cloudflare, read credentials,
enable live collection or change a rule.

## Select a small snapshot

Use the zone [Firewall Events dataset](https://developers.cloudflare.com/logs/logpush/logpush-job/datasets/zone/firewall_events/).
Choose `ndjson` and preferably `timestamp_format: rfc3339ns` in the
[Logpush output options](https://developers.cloudflare.com/logs/logpush/logpush-job/log-output-options/).
Preserve precision when copying data. Keep one approved service, zone,
host and environment per sample. Never send the original to the console.

The supported subset requires six exact field names. This synthetic
example represents one firewall decision.

```jsonl
{"Kind":"firewall","Datetime":"2026-03-10T11:00:00.000000001Z","Source":"waf","Action":"block","MatchIndex":0,"RayID":"0123456789abcdef"}
```

- `Kind` must be `firewall`. `Source` and `Action` accept the documented
  named product and result codes supported by this reader. Values are
  case-sensitive. `unknown` and unrecognized codes stop preparation.
- `Datetime` accepts a zoned RFC 3339 timestamp with up to nine fractional
  digits, or a positive JSON integer of 10 digits for Unix seconds or
  19 digits for Unix nanoseconds within the signed 64-bit range. Avoid
  floating-point conversions and millisecond integers.
- This reader requires a 16-digit hexadecimal `RayID` and a decimal
  integer `MatchIndex` from 0 to 65,535. Index 0 marks the last match
  in a chain. Several rules may have matched one request.
- Choose only the required fields at the source where possible. If
  `ZoneName` or `ClientRequestHost` is present, different nonempty values
  of the same field stop the review. That check cannot prove the service
  assignment. Names are never copied to the prepared file.
- Use a private local `.jsonl` or `.jsonl.gz` copy. A file may contain
  1–500 UTF-8 rows up to 64 KiB and 64 top-level keys per row. The input
  limit is 4 MiB. A single gzip member can expand to 8 MiB. Arrays,
  envelopes, repeated keys and partial JSON are rejected.

## Prepare locally

Use a directory and files owned only by your account. On Unix use
directory mode `0700` and file mode `0600`. On Windows use protected,
user-only permissions on a local fixed drive. The examples assume a
POSIX shell in the sample directory with `bluesoc` on the path. The
Linux VPS kit also provides the command through `bluesoc-lite`.

```sh
bluesoc prepare-export -format cloudflare -file "$PWD/firewall.jsonl"
```

Review `rows`, `edge_actions`, `repeated_rows` and `jsonl_bytes`.
Action counts include repeated rows. The first command writes nothing.
To approve the same file, replace `REVIEW_SHA256` with the local review
digest. A change to any input byte requires another review.

```sh
bluesoc prepare-export -format cloudflare -file "$PWD/firewall.jsonl" -out "$PWD/ready.jsonl" -confirm REVIEW_SHA256
```

Choose a fresh destination on a local filesystem with hard-link support.
The input remains intact. One invalid row or conflicting action stops
the entire preparation. The output limit is 1 MiB. This version produces
at most 252 bytes per decision including its newline.

Only `kind=edge_decision`, UTC `ts`, `edge_source`, `action`, `match_index`
and a pseudonymous `id` remain. The local ID combines a Ray ID, precise
time, product and match index. Cloudflare [does not guarantee unique Ray IDs](https://developers.cloudflare.com/fundamentals/reference/cloudflare-ray-id/).
Identical observations at the same source may therefore collapse, particularly
with coarse timestamps. Keep the prepared file private. It contains no raw
Ray IDs, rule IDs, names, URLs, addresses, user agents or request payloads.

## Confirm the correct service

Under **Add Infrastructure → Cloudflare Logpush export**, select the
service and environment explicitly. Use a new import source with a short
resource alias. Review and confirm only `ready.jsonl`. Additional fields
and raw provider records are rejected. Use the same source for a replay.

In **Log Explorer**, filter by `edge_decision`, product `waf` and action
`block`. Compare occurrence time with the period of the original export.
One match is an observation from the provider. It does not establish the
final outcome of a request or the current state of a policy. Decision
counts stay separate from Nginx traffic, request pairing and lab controls.
