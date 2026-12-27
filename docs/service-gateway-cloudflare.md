# Cloudflare rate-limit contract fixture

[Русская памятка](service-gateway-cloudflare.ru.md)

**Local contract only.** The package `internal/servicegateway/cloudflare` accepts synthetic JSON, produces relative operation descriptions and checks a second independent fixture document. There is no HTTP transport, credential field, cloud connection, browser control or automatic deployment. The [private Nginx lab](service-gateway.md) is the only traffic-changing adapter. A Cloudflare fixture result cannot establish a live action.

## Scope and entitlement

The contract assumes an existing zone and a previously provisioned, disabled rule at a known position. Its host is restricted to a synthetic `.test` name. Both that host and the exact path `/api/login` must match. The rule counts ten requests in ten seconds per source address and data-center characteristic. The block duration after crossing that count is ten seconds. Cloudflare [requires an explicit data-center characteristic for API rules](https://developers.cloudflare.com/waf/rate-limiting-rules/request-rate/). Distributed counters and propagation delay can allow extra requests through. This profile does not behave like the one-request-per-second local Nginx limiter.

The following values reflect the provider's [availability matrix](https://developers.cloudflare.com/waf/rate-limiting-rules/#availability) checked on 2026-12-22. The columns summarize the relevant ceilings. Only the fixed ten-second fixture is implemented.

| Plan | Listed rule allowance | Counting period | Mitigation duration | Fixture treatment |
| --- | ---: | --- | --- | --- |
| Free | 1 | 10 s | 10 s | Refused. Path matching alone cannot distinguish two hosts. |
| Pro | 2 | Up to 1 min | Up to 1 h | Host and path supported. |
| Business | 5 | Up to 10 min | Up to 1 day | Same restricted fixture. |
| Enterprise | Up to 100 in this fixture | Up to 65,535 s | Up to 1 day in the standard list | Requires an explicit allowance from the approved application-security contract. |

Actual Enterprise limits depend on contract terms. The fixture does not assume Advanced Rate Limiting, advanced counting keys, response-field filters or bot-management entitlements. The [mitigation timeout](https://developers.cloudflare.com/waf/rate-limiting-rules/parameters/) controls the response to a rate-limit event. It does not expire an enabled policy. A future temporary lease needs a durable, separately monitored controller capable of restoring the approved previous definition even if the console is unavailable. Volumetric congestion requires upstream capacity and provider protection.

## Supported operations and access boundary

| Step | Relative operation | Checks |
| --- | --- | --- |
| Inspect | `GET /zones/{zone}/rulesets/phases/http_ratelimit/entrypoint` | One known zone-level entry point, phase, ruleset, rule ID, full definition, order and version. |
| Prepare | Local review | Bind the digest to workspace, service, environment, host, plan, scope, rule contents, sibling positions and versions. |
| Enable | `PATCH /zones/{zone}/rulesets/{ruleset}/rules/{rule}` | Fresh preflight must match the original reviewed document. Emit the full definition with `enabled` set to true. |
| Reconcile | Separate entry-point read | Expect only the reviewed change. This conservative fixture requires both numeric revisions to advance by one. A lost or unchanged result remains unconfirmed. |
| Restore | Same single-rule PATCH, then another read | Require the confirmed revision and unchanged siblings. Restore the exact disabled profile. Stop on a later edit. |

For a future adapter, scope access to one zone. The [entry-point read operation](https://developers.cloudflare.com/ruleset-engine/rulesets-api/view/) accepts `Zone WAF Read` for observation. The [single-rule update](https://developers.cloudflare.com/ruleset-engine/rulesets-api/update-rule/) uses `Zone WAF Write`, which is also listed for reads. No account-wide, DNS or unrelated edit permissions are part of this design. The fixture needs no permissions at all.

The [zone-level creation guide](https://developers.cloudflare.com/waf/rate-limiting-rules/create-api/) also describes adding a rule or creating a missing entry point. Both are outside this contract, as are deletion, reordering and replacement of an entire ruleset. A missing rule or unfamiliar option requires operator review. The digest is a consistency check. It provides neither human authorization nor provider-side atomic compare-and-swap. Before connecting a real provider, verify role revocation, exclusive change coordination, remote revision semantics, durable expiry, actual traffic observations, attribution and independent recovery.

## Local restart and inconclusive outcomes

The fixture follows the [phase ordering rule](https://developers.cloudflare.com/waf/rate-limiting-rules/create-api/). Once a rate-limit definition appears, all following entries must also be rate-limit definitions. The target can have later rate-limit peers. Every other definition and its relative position stay in the comparison. A later sibling edit prevents restoration.

1. Call `PreviewRead` with a simulated HTTP 200 response to the exact zone entry-point GET. Check the resulting review digest before preparing an enable operation. Raw document helpers assume the caller already checked the response source.
2. `PrepareEnable` and `PrepareRestore` each describe one relative edit. The test harness saves the small `Record` before simulating an edit and retains the expected `ID` separately. The record holds a version, two revision counters, the prior enabled flag and a digest of sibling definitions and positions. No response body or credential is retained.
3. Start from the same binding, expected ID and saved bytes after a simulated restart. Supply a new GET response to `Resolve`. It cannot return another PATCH. A lost response permits a fresh read. It does not permit resending the change.

| State | Meaning |
| --- | --- |
| `enabled_in_fixture` | Only the expected configuration change was observed. The resulting receipt permits a separate review of the return to the disabled profile. |
| `restored_in_fixture` | A fresh read matches the exact expected restoration. |
| `unconfirmed` | The GET failed, returned the old revision, lacked its error list or included ambiguous values, such as two `enabled` fields. |
| `conflict` | The operation, record ID, scope or a sibling disagrees with the saved review. Stop for operator review. |
| `unsupported` | The plan, entitlement or fixture scope is unavailable. |

The ID checks consistency against the separately retained expectation. It cannot authenticate a replacement of both copies. The test simulates a restart by reopening the record in a temporary directory. No provider daemon, durable production scheduler, remote approval or live propagation check is included.

## Reproduce

```sh
go test -count=1 -race -v ./internal/servicefixture ./internal/servicegateway/cloudflare
```

The local stand checks an exact rule edit and restoration, changed siblings, stale approval, a lost reply, reused reviews, unsupported plans, scope changes and incomplete documents. No network or account is used.
