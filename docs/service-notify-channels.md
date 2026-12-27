# Offline notification format checks

[Русская памятка](service-notify-channels.ru.md)

Only the [local webhook recipient](service-notify.md) has a delivery worker. The additional Slack, Discord, Telegram and email adapters are **offline format contracts**. They prepare example documents and compare fixture replies. They are absent from the live channel selector, have no provider transport and cannot mark a message as delivered or read.

`internal/servicenotify/channels.Render` accepts one synthetic webhook body or a line from the local recipient's `receipts.jsonl`. The decoder checks the fixed schema and rebuilds the text from the service rule catalog. It includes the service ID, priority, event type, approved route when available and case reference. It does not include raw events, recipient configuration, analyst identity, free-form notes, action URLs or buttons. The notice asks the operator to review the case in the console.

| Format | Local document | Expected simulated response |
| --- | --- | --- |
| Slack | JSON with fallback text and a section containing [plain text](https://docs.slack.dev/reference/block-kit/composition-objects/text-object/). | HTTP 200 and `ok` as described in [Incoming webhooks](https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks/). |
| Discord | [Webhook](https://docs.discord.com/developers/resources/webhook#execute-webhook) content with mention parsing disabled. The contract requires `wait=true`. | HTTP 200, a message ID and matching content. A silent 204 cannot establish the expected confirmation. |
| Telegram | [sendMessage](https://core.telegram.org/bots/api#sendmessage) with plain text, link previews disabled and the intentionally inert fixture ID zero. | HTTP 200, `ok=true`, a positive message ID, the fixture chat ID and matching text. No bot is configured. |
| Email | [Internet message](https://datatracker.ietf.org/doc/html/rfc5322) with reserved `.invalid` addresses, creation date, stable message ID and [MIME](https://datatracker.ietf.org/doc/html/rfc2045) quoted-printable plain text. | Simulated [SMTP 250 after the data terminator](https://datatracker.ietf.org/doc/html/rfc5321#section-3.3). This only models server acceptance. |

## Interpreting the simulated reply

`Draft.Assess` compares the reviewed format, media type, wait flag and exact body. An edited draft returns `draft_changed`. Re-render from the same minimized receipt after restart. A detached serialized draft lacks this comparison context. Shared JSON checks reject ambiguous fields such as two `ok` values or two different chat IDs in the same object. A Discord reply needs a positive unsigned 64-bit decimal ID in canonical form.

`matches_fixture` means only that the local sample matched the format above. An uncertain result stays `unconfirmed`. Examples include a timeout, HTTP 500, a silent Discord 204, contradictory Telegram success and error fields, and an SMTP 354 before message data. The check never forwards the notice or changes a queue record. Slack's `ok` and SMTP 250 alone cannot identify a particular person or establish reading.

The HTTP fixtures classify 400, 401, 403 and 404 as `declined`. HTTP 429 returns `rate_limited`. When available, `retry_after_seconds` is an advisory value. Missing, invalid or ambiguous hints are omitted. No timer runs in these adapters.

* [Slack](https://docs.slack.dev/apis/web-api/rate-limits/#responding-to-rate-limiting-conditions) supplies an integer `Retry-After` in seconds.
* [Discord](https://docs.discord.com/developers/topics/rate-limits#exceeding-a-rate-limit) can also supply a fractional `retry_after`. The fixture shows the larger valid hint if both are present.
* [Telegram](https://core.telegram.org/bots/api#responseparameters) can supply integer `parameters.retry_after`. The fixture requires `ok=false` and `error_code=429`.
* [SMTP](https://datatracker.ietf.org/doc/html/rfc5321#section-4.2.1) uses temporary 4xx failures and permanent 5xx refusals, shown as `temporary_failure` and `declined`.

## Reproduce

Run the local tests from the checkout root.

```sh
go test -race -count=1 -v ./internal/servicefixture ./internal/servicenotify/channels
```

The checks use synthetic notification, recovery and test records. They cover unrelated fields, unknown formats, malformed responses, mismatched recipient or message, and standard email parsing. There is no provider login, network request, SMTP session or external message. A deployable channel would also need operator-approved recipient binding, independent secret management, network policy, delivery retries, receipt correlation and provider-specific verification.
