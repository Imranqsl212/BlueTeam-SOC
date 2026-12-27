# Compare one file already observed by Fleet

[Русский](service-integrity.ru.md) · [Linux Fleet reader](service-input-fleet.md) · [Service API](service-api.md)

Use this option only when an approved **Linux Custom** device already sends
file integrity observations to Fleet. Minimal and a system log export alone
provide no file comparison. The service reads committed Fleet records.
It never opens the file or starts collection.

Fleet retains the original path, file metadata, digest or error under its own
access and retention policy. Service readers see the label and result with
ordinary event metadata, including the resource alias, source, times and an
opaque ID. Use a neutral label. Keep both digests private. If you use
[Blue Inbox](service-inbox.md), upgrade it before registration. An old
receiver may reject the new notification without a retry.

## Select the reference privately

Here is a synthetic example for the `shop` service in `production`. These
commands hash two literals on Linux. The path has no final newline. The
approved contents are `release=blue` followed by one LF.

```sh
printf '%s' '/synthetic/blue-control.txt' | sha256sum &&
printf 'release=blue\n' | sha256sum
```

Use exactly the UTF-8 path string Fleet records, including case, separators
and spaces. The comparison does no path cleanup or link resolution. Set
`expected_sha256` from an independently approved reference. Both digests
use 64 lowercase hexadecimal digits. The label must match
`^[a-z][a-z0-9_-]{0,39}$`.

Back up the existing receiver configuration. Merge this mapping into the
private `-service-inputs` file, mode 600 in a private directory. Preserve
the other entries. Replace the synthetic ID, alias, workspaces, reference
and path digest with the approved values. Use a fresh source ID.

```json
{
  "workspaces": ["svc-lab"],
  "inputs": [{
    "workspace": "svc-lab",
    "service": "shop",
    "environment": "production",
    "source": "release_node",
    "format": "linux",
    "resource": "edge-one",
    "fleet": {
      "workspace": "fleet-cedar",
      "device_id": "11111111111111111111111111111111",
      "file_check": {
        "label": "release_marker",
        "path_sha256": "401292c79ea953fec6d3167be1fffac6d503177f2795e72608dab25b85232a6a",
        "expected_sha256": "7684d8230719f42acf44aefc89a8d3ec6b538bb92ae9545234af579cbcac99c8"
      }
    }
  }]
}
```

This example uses Lite. On Team, use the primary receiver and add `admin`
inside `fleet`. That named transfer administrator must hold admin rights to
both workspaces in the local policy and PostgreSQL. Restart the receiver
with its existing database, registry and permissions.

## Confirm the label once

As a service manager, use `GET /api/v1/services` with `X-Workspace: svc-lab`.
Check the connector's service, environment, resource and `file_label`.
For the existing service, send this JSON to `POST /api/v1/services/shop/sources`
under the same workspace and origin. Only registration takes
`confirm_file_label`. The response field `file_label` is read-only.

```json
{
  "id": "release_node",
  "mode": "live",
  "resource": "edge-one",
  "format": "linux",
  "trusted_request_id": false,
  "confirm_file_label": "release_marker"
}
```

Only Fleet receipts committed after registration are eligible. After a
matching observation, check `GET /api/v1/services/shop/events?source_id=release_node`
for `file_check`. Ordinary JSONL readers and manual imports cannot supply
this comparison. On a change to the device, label, path or reference,
retire the previous reader and register a new ID. A service pause stops
the copy. Fleet can continue receiving records and the reader may catch
up after resume. Revocation preserves prior evidence under retention.

## Interpret the last observation

The source shows `file_observed_at` and `file_integrity` after its first
eligible result. An unchanged file can have no new observations. Check the
reader's current status separately. A heartbeat never updates this result.

| Result | Meaning |
| --- | --- |
| `match` | Fleet reported the approved digest. |
| `different` | The observed digest differs. Review authorized changes. |
| `unavailable` | Fleet reported an error for the selected path. Check the device in Fleet. |

A timestamp more than 30 seconds ahead stays in history only. At equal
times `different` takes precedence over `unavailable`, then `match`.
A newer repeat of the same result only advances `file_observed_at`,
without another case or notification. The medium `file_review` rule keeps
one active case per source and label for `different` or `unavailable`.
A later `match` restores the technical result. A person still decides
how to resolve the case.

## Verify the installed Linux pair

The [isolated guest exercise](service-input-build.md#optional-file-comparison-through-services)
runs the installed Custom agent and collector against one synthetic marker.
It checks a match, a one-byte change and restoration through Fleet, SQLite
and the service API. The source requires a separate confirmation of its
label. The case keeps its original evidence after recovery. This exercise
uses no operator file and runs separately from the browser check.

## Repeat the browser check

From the repository root with local dependencies and Chromium available,
run `make verify-protection-file`. The test uses a temporary SQLite database,
a loopback mTLS receiver and synthetic file observations. It registers the
reader in one browser, follows the changed file to its case at 390 pixels
in a second browser and confirms recovery in a third. Duplicate submissions
must leave the same evidence IDs. No agent or collector runs on the host.

Run `go test -race -count=1 -run 'Test(FleetFileReview|ServiceFleetIntegrity)' ./internal/app`
for the registration, note, history and receipt checks. The Team restart
and access test needs the [disposable PostgreSQL setup](team.md). Check
the output with `-v` before reporting a pass for that test.
