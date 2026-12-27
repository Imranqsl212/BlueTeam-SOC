# Connect structured service logs

[Русский](service-input.ru.md) · [First record on a VPS](one-site.md)

Use one UTF-8 JSON object per line in a dedicated file for each source. Give
the server read access only to the approved exports. Configure each file
under its own workspace, service, environment, resource alias and source ID.
Use a separate file for each virtual host, even when applications share a
machine. A hostname, client address or a value inside a row cannot select a
service.

The service reader accepts up to 64 KiB per row, 64 top-level fields and no
duplicate field names, including case variants. Times use RFC3339 with a zone
and up to nine fractional digits. Arrival and ingest clocks are separate from
the event clock. Use synchronized clocks. The Linux export uses observation
time when the original time is unavailable.

See [Docker and CloudTrail exports](service-input-exports.md) for native
timestamps, event IDs and supported fields in those two formats.
For an enrolled Linux node, follow
[Connect one Linux device to a service](service-input-fleet.md)
([Русский](service-input-fleet.ru.md)). The server can read new Fleet
receipts in the background without an intermediate JSONL export.

For Nginx, application and Linux rows, use a stable opaque event `id` of up
to 128 ASCII characters starting with a
letter or digit. The remaining characters may include letters, numbers,
periods, underscores, colons and hyphens. Distinct requests need distinct IDs
within the source. IDs are scoped to the workspace, service, environment and
source. A changed record with the same ID is a conflict. If ID is absent,
the reader hashes the cleaned record. Two indistinguishable rows then collapse
to a single observation.

## Nginx

Configure routes as literal templates of up to 96 ASCII characters, including
the initial slash. Avoid `//` and `..`. Keep the same reviewed labels in
Nginx, the application and the service's route list. Map other paths to a
constant such as `/other`. Register that label too. Never log the request line,
query string, cookies, client IP, authorization headers or body. This example
uses fields from the [Nginx log module](https://nginx.org/en/docs/http/ngx_http_log_module.html)
and [limit request module](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html#variables).
The decision field requires Nginx 1.17.6 or later.

```nginx
# http context
map $uri $service_route {
    default     /other;
    /           /;
    /api/login  /api/login;
    /api/orders /api/orders;
}
log_format service_events escape=json
    '{"ts":"$time_iso8601","msec":$msec,"id":"$request_id",'
    '"request_id":"$request_id","method":"$request_method",'
    '"route":"$service_route","status":$status,"request_time":$request_time,'
    '"decision":"$limit_req_status"}';
# In the selected virtual host, specify the dedicated export file.
# access_log /var/log/nginx/shop.jsonl service_events;
# In its upstream location, replace the incoming header.
# proxy_set_header X-Request-ID $request_id;
```

Use **trusted request IDs** only when Nginx generates
[`$request_id`](https://nginx.org/en/docs/http/ngx_http_core_module.html#var_request_id),
overwrites the incoming header and only that proxy can reach the application.
The gateway and application must both use the same 32 lowercase hexadecimal
characters. Leave trust off for client-supplied IDs. The reader then omits
them. The separate `id` field must also come from the event producer.

Nginx `request_time` is in seconds with up to three fractional digits.
The normalized latency is in milliseconds. Optional numeric `msec` supplies
the Unix seconds and three fractional digits for `ts`. Both must describe
the same second. Preserve `PASSED`, `DELAYED`, `REJECTED`, `DELAYED_DRY_RUN`
and `REJECTED_DRY_RUN` as distinct values. A dry-run signal describes a
forecast. A missing decision, empty string or dash means unknown.

## Application and Linux node

The application supplies the HTTP method, route, numeric status and
`latency_ms`. It may supply an explicit `auth` of `denied`, `success`,
`admin_success` or `role_changed`. Omit that field for an ordinary order.
An HTTP 200 alone cannot establish a successful login. Record deployments
as separate `deploy` events with their own IDs and times.

Use Linux `service_start`, `service_stop` or `service_failed` with a simple `.service` unit,
`process_observed`, `process_start` or `process_exit` with an approved short
executable name, `login` with an explicit outcome, or `heartbeat` and
`shutdown`. A first observation of a process does not establish when it
started. Omit usernames, process arguments, environment variables, paths and
all other identifiers from the export.

For a live Linux file, send a new heartbeat every five seconds. The
observation and receipt must both be within 30 seconds of the current
time and of each other. A `shutdown` keeps the source offline until a
current heartbeat strictly later than the shutdown. Replaying old records
or submitting an event with a future clock outside the window cannot
restore visibility. Fleet schema 1 reports health without a shutdown row.

Examples are [Nginx](../internal/serviceinput/testdata/nginx.jsonl),
[application](../internal/serviceinput/testdata/app.jsonl) and
[Linux](../internal/serviceinput/testdata/linux.jsonl). These are fixed-time
synthetic records. Use fresh timestamps for a live window.

## Interpreting the request count

Only the minimized JSON enters the service journal. Review the source
exports separately because Blue SOC cannot retroactively redact files
already written by another program. Follow
[OWASP logging guidance](https://cheatsheetseries.owasp.org/cheatsheets/Logging_Cheat_Sheet.html#data-to-exclude)
when choosing export fields. Keep original source logs and collector state
outside any shared case.

Matching takes place inside one authorized workspace, stream, service and
environment. Training and live observations remain separate. The event
timeline keeps both records. The request view counts
a unique proxy and application pair once. Proxy status, latency and observed
decision describe the gateway. Only the application supplies login outcomes.

| Confidence | Interpretation |
| --- | --- |
| `paired` | A single record on each side has the same trusted ID, method and route. The clocks are within five minutes and the gateway did not reject the request. |
| `proxy_only` | Count the observed request. There is no corroborating application record. |
| `app_only` | Count an unmatched application request unless an unkeyed proxy row in the same scope has the same method and route within five minutes. |
| `untrusted` | No trusted ID is present. Count proxy rows. Count an application row only if there is no proxy row in the same scope with the same method and route within five minutes. |
| `ambiguous` | ID reuse, conflicting method or route, a clock gap, or a rejected request with an application row prevents linking. Only proxy rows count. |

Count only rows with `counted=true`. These conservative totals can undercount
when sources are unkeyed, delayed or missing. Supply the whole relevant window
before correlating, including late rows, and filter after joining. Correlating
independent pages can count a pair twice.

From a development checkout, run `go test -count=1 ./internal/serviceinput`.
The [shiftable examples](../internal/serviceexample/scenario.go) supply six
explicit denials among eight sign-ins and two successful orders. The control
has twice as many requests with no denials. The tests exercise the service
reader and the same JSONL importer used by the server.
