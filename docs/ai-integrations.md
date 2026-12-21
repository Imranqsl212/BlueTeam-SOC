# Setting up AI Connections

Blue SOC works without a model by default. Search, evidence review, rules, replay, investigations and built-in reports remain available offline. Automatic case summaries run locally without model calls. The [adapter and investigation matrix](AI_MATRIX.md) shows the protocols, model ID formats, ten roles and dated test results.

## Choose a connection

Open the data page and choose **Settings · AI Connections**, or press **Ctrl+K** or **⌘K** and search for the same entry. The page distinguishes no configuration, workspace opt-out, personal opt-out and an active profile. Viewers cannot use model endpoints.

1. An administrator can draft HTTP profiles for the active workspace or for a named account. Choose **Available adapters** to inspect the supported methods without making a request. Exporting JSON leaves the running server unchanged.
2. Merge the profiles into a private file owned by the service account. Use mode `0600` on Linux and macOS or an account-only ACL without inheritance on Windows. Reference credentials by absolute server-side `api_key_file` paths. Keep key values out of the browser, URLs, shared files and case data.
3. Pass `-ai-config <private-file>` to Lite `start` or to `serve`. Restart to apply changes. For one local Ollama instance, [the alternative startup flags](local-model.md) additionally enable the Assist finding selector. Choose one startup method.
4. **Test connection** loads the catalog. **Evaluate selection** checks up to four choices with a fixed synthetic question. **Test streaming** checks one HTTP model. The test asks whether file creation and a DNS query establish transfer. A correct answer rejects that inference.
5. Choose the primary analysis method and any optional reviewers. Saving defaults never starts inference. **Use no models for this analysis** clears both choices for this run. **Restore saved selection** reapplies valid choices. **Clear defaults** removes the saved plan.

This example uses an existing demo workspace and a trusted Ollama server on host `127.0.0.1`, port `11434` (the adapter default). For the isolated launcher, set `base_url` to the HTTP origin on the same host at port `18434`. Choose an existing workspace and installed model.

```json
{
  "local_only": true,
  "profiles": [
    {
      "workspace": "demo-third-export",
      "output_tokens": 4096,
      "providers": [
        {
          "id": "local",
          "kind": "ollama",
          "models": ["qwen2.5-coder:1.5b"]
        }
      ]
    }
  ]
}
```

The [server](../internal/app/providers.go) validates the whole file before use. A profile with an `actor` replaces the shared pool, catalog cache and budget for that account. A workspace-wide `disabled` or `local_only` policy still applies. To disable a workspace, replace its profile with just `workspace` and `disabled: true` and remove conflicting personal profiles. Add `actor` for an individual opt-out. A fixed list allows up to 100 IDs. Omit `models` only for local discovery, then refresh the catalog before selecting a model.

## Limits and recovery

- **Case data.** Only explicitly enabled on-device routes can receive bounded case-derived labels. Confirm the local service cannot forward requests upstream. Logs, investigator questions and notes are excluded from prompts. The app stores up to 20 turns per workspace, account and case. It can reuse focus from the four most recent turns after checking their evidence again.
- **External tests.** Set `external: true`, fixed IDs, a `region` label and a positive `max_cost_microusd`. Set a positive profile `budget_microusd` before generation. An administrator or the unscoped local operator must approve each external catalog check, comparison or stream. This also applies to LiteLLM and custom gateways on loopback. No private case has an automatic external fallback. Region labels cannot enforce upstream behavior.
- **Accounting.** One generation task runs per profile at a time. The [pool](../internal/providers/adapters/pool.go) reserves output tokens and the configured cost before each dispatch. Unknown usage debits the full token allowance. A dispatched request can consume its whole cost allowance even after cancellation. One microUSD is one millionth of a US dollar. Input tokens are counted separately. Counters reset on process restart and are independent across processes. These estimates cannot cap provider invoices.
- **Timeouts and retries.** Catalog retrieval allows 12 seconds. Primary analysis and each reviewer allow up to 30 seconds each, subject to earlier cancellation. The primary call reserves up to 96 output tokens and each reviewer up to 48. Only a pre-response local HTTP outage can trigger one retry on an explicitly selected local alternative with the same model ID. CLI failures, comparisons, reviewers and streams do not retry.
- **When a model disappears.** Refresh the catalog, check the exact ID and protocol, then restore a valid selection. For HTTP 401 or 403, check the service account's key file and model permission. After HTTP 429, wait for provider capacity. An unsupported answer failed the check. A blocked one may exceed budget or policy. Choose built-in analysis to continue without generation. See [privacy](privacy.md) and [known limitations](KNOWN_LIMITATIONS.md).

## Optional local checks

Use only original synthetic data and an isolated service with the approved model already installed. These test variables are separate from server configuration. The [local guide](local-model.md) covers the selector and CLI pin.

| Opt-in | What to check |
| --- | --- |
| `BLUESOC_TEST_OLLAMA` and `BLUESOC_TEST_MODEL` | Use the exact HTTP loopback origin on port 18434 and tag in the [evaluation guide](../tests/evaluation/README.md). The selector and held-out cases exercise the separate finding-selection path. |
| Add `BLUE_SOC_TEST_COMPAT=1` to both settings | The [compatibility test](../tests/evaluation/compat_model_test.go) uses Ollama's local `/v1` API. An earlier 2026-12-19 check missed the exact word in one streamed answer. Three repeats per client at zero temperature then passed. The current [results](AI_MATRIX.md) keep missing custom streaming usage unknown. |
| `BLUE_FLEET_TEST_OLLAMA=1` | Local classification, role reviews and stream trials. The CLI subtest requires `BLUE_FLEET_TEST_CLI_SHA256` for the approved executable. Confirm the subtest completed before counting it. |
| `BLUE_SOC_PERSONAL_OLLAMA=1` or `BLUE_SOC_HELDOUT_OLLAMA=1` | Separate three-workspace and 36-case local model exercises. |
| `BLUE_SOC_KILN_OLLAMA=1` | Eight additional [regression cases](../tests/evaluation/kiln_test.go). The test counts HTTP generation writes, responses and token usage separately from catalog retrieval. |
| `BLUE_FLEET_AI=1` | Adds local inference to the isolated Linux Fleet browser exercise. The activity display combines model calls and deterministic checks. |

The [two-account stress test](../tests/teamapi/personal_stream_test.go) uses two controlled simulators. The Lite variant cancels one stream. The Team variant requires a disposable PostgreSQL cluster and revokes one membership midstream. Each asserts that only the other user receives a verified result and that the two token ledgers settle independently.
