# Check Nginx and application records before connecting

[Русский](service-input-pair.ru.md) · [One VPS](one-site.md) · [Record formats](service-input.md)

Check two **approved offline samples** of one service before registering
its live readers. An invalid row in a live file can advance the reader's
position. This review uses the same normalizer and request matching rules
in memory, starting with no prior observations.

## Try a private example

In the unpacked Linux VPS kit, use a normal account and keep this shell
open. This first block creates **only synthetic samples** in a new
directory. Stop if the directory already exists or a command fails.

```sh
umask 077 &&
sample="$HOME/blue-pair-sample" &&
mkdir -m 700 "$sample" &&
printf '%s\n' '{"ts":"2026-03-10T11:01:09Z","id":"edge-1","request_id":"11112222333344445555666677778888","method":"GET","route":"/api/orders","status":200,"request_time":0.024}' > "$sample/nginx.jsonl" &&
printf '%s\n' '{"ts":"2026-03-10T11:01:08.999Z","id":"app-1","request_id":"11112222333344445555666677778888","method":"GET","route":"/api/orders","status":200,"latency_ms":18}' > "$sample/app.jsonl"
```

Run the review with trust off. The standalone executable is `bluesoc`.

```sh
./bluesoc-lite check-pair -nginx "$sample/nginx.jsonl" -app "$sample/app.jsonl" -route /api/orders
```

Expect `paired_requests=0`, `ignored_request_id=1` on each side and
`next_check.code=verify_gateway`. Matching strings cannot prove origin.

For this synthetic example, repeat with trust enabled. On your own service,
first verify that the gateway replaces client-supplied IDs and that the
application records only the ID forwarded by that gateway. This flag
models trust on both sources. If either is unverified, leave trust off.

```sh
./bluesoc-lite check-pair -nginx "$sample/nginx.jsonl" -app "$sample/app.jsonl" -route /api/orders -trust-gateway
```

The example should give `paired_requests=1`, `counted_requests=1` and
`next_check.code=review_registration`. No configuration was changed.

## Review your samples

Use two distinct, finished `.jsonl` copies from the same service,
environment and interval. Choose minimized exports outside any live input
directory. Use absolute paths to private regular files under a private
directory owned by your account. On Unix use directory mode `0700` and
file mode `0600`. On Windows use a local fixed drive and protected,
user-only permissions on the directory and files. Each file needs 1–500
complete UTF-8 lines ending in LF or CRLF, up to 64 KiB per line and
1 MiB total. A blank line or broken JSON stops the whole review, as it
would stop a live reader's page. A valid JSON record with unsupported
fields or values can instead count as an invalid row.

Repeat `-route` for each of the 1–32 distinct approved templates you will
register. Shell history or process listings may retain arguments. Keep
names and templates free of private identifiers, raw URLs and secrets.
Do not paste log content into a command.

Read `next_check.guidance` first. Review the counts even when the command
succeeds.

| Observation | What to check |
| --- | --- |
| `invalid_rows` | Check field names, timestamp zones and units. `outside_routes` and `invalid_request_id` detail invalid rows and can overlap. |
| `missing_request_id` or `ignored_request_id` | Check the per-source HTTP rows. Both sources need an explicitly trusted gateway ID, 32 lowercase hexadecimal characters. |
| `different_route_pairs` or `different_method_pairs` | Compare the labels for a unique shared ID. Both details can refer to one `different_request_pairs` entry. |
| `clock_gap_pairs` | Check clock offsets. More than five minutes prevents a match. |
| `nginx_only` or `app_only` | Check the sample windows. Different IDs stay separate. `nginx_only_rejected` can be expected when the gateway refused a request. |
| `gateway_rejected_pairs` | The application also recorded an ID the gateway reported as rejected. Check the two exports. |
| `reused_request_id_rows` | More than one distinct observation on one side makes every row for that ID ambiguous. |
| `duplicate_rows` or `conflicting_rows` | The first observation of an event ID in each file wins. Replays and conflicts add no HTTP rows. Deployments count separately. |

`counted_requests` covers the entire sample and can include unpaired
observations. The panel counts its selected time range. If a live reader
has already rejected an approved template, [add the template](service-console.md#add-http-route-templates-to-a-service)
and check a fresh observation. Earlier rejections are not replayed.

Exit 0 means the review ran. Exit 2 means the
options, access, limits or review failed. The report contains counts,
the trust setting and one fixed suggestion. No record, identifier,
timestamp, path or route is printed. The command opens no database,
uploads nothing, writes no files and never starts or enables a reader.
It cannot check past imports, endpoint access or future delivery.
