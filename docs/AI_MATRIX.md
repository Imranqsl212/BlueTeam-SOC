# AI connections and investigation evidence

Preview checked on **2026-12-19 UTC** with original synthetic cases. No cloud account or paid request was used. The only real inference backend was an isolated, cloud-disabled Ollama service running `qwen2.5-coder:1.5b`.

## What each status establishes

1. **Adapter available** means Blue SOC contains a client. Viewing **Settings · AI Connections → Available adapters** makes no provider request.
2. **Contract passed** means a controlled loopback server accepted the request and returned a fixture. All 18 HTTP kinds generated fixture answers. The tests checked 17 model lists and a clean refusal from Vertex. Streaming passed for 21 variants, including three optional Responses routes. The CLI also has a separate helper-process test.
3. **Catalog discovered** means a directory request succeeded. **Test connection** does this without generation. A manual ID can work even when discovery is unavailable.
4. **Configured** means the operator enabled this route in the active workspace or personal profile. An allowlist, saved default or cached ID gives no assurance of availability.
5. **Real response** requires a generation from an actual model. **Evaluate selection** checks up to four models on a synthetic question. **Test streaming** checks one HTTP route. The UI shows progress and the verified result without appending model fragments to a case.
6. **Investigation evaluated** requires checks against known evidence and expected abstentions. The measurements below cover only specific local workflows.

## Route matrix

Use the API root without the operation suffix, credentials, query or fragment. Local defaults use HTTP on numeric loopback. External roots require HTTPS for remote destinations. See [operator setup](ai-integrations.md) for profiles, approval and budgets.

**Chat** appends `/chat/completions`. **Responses** appends `/responses`. Set `responses: true` to switch when both protocols are listed. Streams use SSE except native Ollama HTTP, which uses NDJSON. **List** means the adapter requests `/models`. The catalog column describes implementation and simulated behavior. The final column records real requests only.

| Kind | Root and model input | Generation | Catalog | Real evidence |
| --- | --- | --- | --- | --- |
| **Local case routes** | Require a trusted on-device service and `external: false` | | | |
| Ollama `ollama` | Port 11434 by default, installed local tag | `/api/generate` | `/api/tags` | Local list, answers, stream, cases and roles |
| LM Studio `lmstudio` | Port 1234, `/v1`, loaded ID | Chat | List | None |
| llama.cpp `llamacpp` | Port 8080, `/v1`, server alias | Chat | List | None |
| vLLM `vllm` | Port 8000, `/v1`, served ID | Chat | List | None |
| Ollama CLI `ollama` | Fixed port 18434 and tag above, executable pin | One JSON answer, no stream | HTTP tags and show checks | Local case and references |
| **External test routes** | Require explicit approval even for local gateways | | | |
| OpenAI `openai` | `/v1`, model ID | Chat / Responses | List | Ollama compatibility only |
| OpenRouter `openrouter` | `/api/v1`, full publisher/model with suffix | Chat | Weekly text list | None |
| Anthropic `anthropic` | `/v1`, model ID, `x-api-key` | `/messages` | Paged list | None |
| Gemini `gemini` | `/v1beta`, bare ID, `x-goog-api-key` | `/models/{id}:generateContent` | Paged list | None |
| DeepSeek `deepseek` | Service root, model ID | Chat | List | None |
| LiteLLM `litellm` | Port 4000, `/v1`, proxy alias | Chat | List | None |
| Compatible `custom` | Operator API root, model ID | Chat / Responses | List | Ollama compatibility only |
| Hosted Qwen `qwen` | Regional compatible root, model ID | Chat | List | None |
| Mistral `mistral` | `/v1`, model ID | Chat | List | None |
| xAI `xai` | `/v1`, model ID | Responses | List | None |
| Groq `groq` | `/openai/v1`, model ID | Chat | List | None |
| Azure OpenAI `azure` | Resource OpenAI root, deployment name, `api-key` | Chat / Responses | List if exposed | None |
| Bedrock `bedrock` | Regional compatible root, model ID | Chat | Mantle `/v1` list, manual on `/openai/v1` | None |
| Vertex AI `vertex` | Project compatible root, publisher/model | Chat | Manual only | None |

Other authenticated HTTP clients send bearer credentials. Blue SOC does not implement AWS request signing or automatic OAuth renewal. Check exact roots, protocol support and access with the operator before approving any synthetic test. A loopback proxy can still forward requests. Keep such routes external.

### Reading the first 100

Under **Settings · AI Connections**, choose a configured route, select **Test connection** and expand **Catalog**. The UI sends `POST /api/v1/providers/test` to refresh the list. A later `GET /api/v1/providers` includes the cached result for the active profile. For the pinned CLI, discovery still uses the local HTTP service. The CLI can generate only with its approved tag.

OpenRouter requests weekly text ranking with `output_modalities=text&sort=top-weekly`. Blue SOC preserves returned order, filters for eligible text models and deduplicates IDs. Other adapters use provider order. Check source, retrieval time and total against the retained count. A failed or partial refresh leaves the previous successful catalog in place. Treat it as stale. The catalog marks the last successful retrieval as stale after 24 hours. OpenRouter may include input and output rates per token. The console displays both in USD per million tokens, preserving the decimal precision of the listing. When both rates are known, enter expected token counts to calculate an estimate locally. Unknown rates stay unavailable. The estimate excludes discounts, surcharges and non-token fees. The operator's per-call limit and running budget are separate controls.

The [catalog fixture](../internal/providers/adapters/pool_test.go) on 2026-12-19 retained 100 of 150 eligible models and then all 37 of a shorter list. A separate [browser fixture](../tests/browser/ai-locales.mjs) displayed a stale OpenRouter listing in English and Russian. For 8,000 input tokens and one output token it showed an estimated 0.0010075 USD. The simulator also supplied 100 entries without prices. All showed unavailable rates. No live OpenRouter ranking or price validation was performed.

### Weekly text directory verification

On 27 December 2026 a separate offline replay of the [weekly text directory](https://openrouter.ai/api/v1/models?output_modalities=text&sort=top-weekly) preserved the first 100 distinct eligible IDs in [provider order](https://openrouter.ai/rankings). The public response had 496 entries. Blue SOC retained 467 eligible IDs after excluding 29 moving aliases beginning with `~`. SHA-256 of the original response was `a0e803d1190d2abea7d351f1cefe8848886d4bfcc1353401393381d68efcab56`. The list changes over time. This observation covers directory metadata only. No inference, account eligibility or price was verified on this provider.

## Who decides what in a case

All ten [roles](../internal/analyst/analyst.go) work offline. One optional primary classification receives linked event types. Up to six optional [reviewers](../internal/analyst/reviews.go) each receive a bounded list of observations. Imported logs are untrusted. The model receives neither raw records nor an execution tool. The application checks decisions against the scoped evidence and supplies the displayed wording and references. A failed check cannot create a verified model finding.

| Role and question | Local work and verification | Optional model decision |
| --- | --- | --- |
| Orchestration · Which events matter? | Check case membership, host, time and prior focus. Recompute the exact pattern and next check. | File, DNS, both or neither |
| Triage · What merits attention? | Rank alerts. Require the chosen relation to exist or confirm a match alone. | Select one observed relation |
| Investigation · Who started the process? | Match process identities. Compare direct parent time with the latest prior event. | Parent earlier, latest, time only or no prior |
| Intelligence · Was DNS observed? | Link the query to this process. Reputation and transfer remain unknown. | None |
| Behavior · Is there a contrasting launch? | Require the same image and two distinct linked parents for a contrast. | Zero, one or different contexts |
| Detection · Would a narrower rule help? | Preview a rule if supported. Compare added and removed matches in this case. Never install it. | None |
| Forensics · Is provenance present? | Count well-formed record digests. File contents remain unchecked. | Missing, partial or complete |
| Verification · In what order? | Verify claim scope and timestamps. Equal times leave order unresolved. | File/DNS order, tie, single event or neither |
| Reporting · What can we state? | Build technical and executive summaries from checked claims, gaps and caveats. | None |
| Response · What should a human check? | Require evidence for the recommendation. Never execute a response. | Authorization, schedule, jobs, file or network records |

## Measured results

The [36-case evaluation](../tests/evaluation/observatory_test.go) checked claim wording, roles, ordered event IDs, scope and time against a separate answer key. It includes missing data and untrusted messages. A DNS query alone cannot establish file transfer or compromise.

| Same 36 cases | Model calls | Required abstentions | Unsupported claims accepted | Valid citations | Failed cases |
| --- | ---: | ---: | ---: | ---: | ---: |
| Built-in checks | 0 | 24/24 | 0 | 239/239 | 0 |
| Local Qwen over HTTP | 72 | 24/24 | 0 | 314/314 | 0 |

Both modes correctly refused all 10 transfer or compromise inferences and had zero unnecessary abstentions. Local Qwen completed 36 classifications and 36 chronology checks over 10 distinct prompts with no request errors. Its extra citations include reviewer references to existing evidence. The local evaluation took 18,974 ms with 9,666 input and 630 output tokens. Cost was unknown. The scorer also caught a missing answer, two false model responses and seven corrupted reports. These checks measure constrained decisions only.

In one dedicated run on 2026-12-19, the seven passing test paths account for 128 generation attempts on this model, including the 72 above. Of these, 127 completed and one stream was cancelled intentionally. Catalog reads, simulators and the proxy outage are excluded.

- A [review exercise](../internal/analyst/reviews_test.go) verified 21 decisions across triage (2), investigation (4), behavior (3), forensics (4), verification (6) and response (2). The [finding selector](local-model.md) made 24 correct selections on six cases with 48/48 citations.
- The [native stream](../internal/providers/adapters/pool_stream_test.go) completed in 11 chunks. A second request was cancelled after progress. Each of the OpenAI and custom clients listed the local model, returned a Chat answer and streamed the same answer in two chunks. The custom stream reported no token usage. Responses had fixture coverage only.
- The [Fleet test](../internal/analyst/ollama_test.go) made four HTTP calls for file, DNS, both and neither. It skipped CLI without a pin.
- [Three concurrent workspaces](../internal/app/personal_live_test.go) reused the same local case ID. One worked offline, one made a real local call and then lost its proxy, and one switched simulated models under a strict budget. Each committed two turns. Only the test proxy was stopped.

**Separate checks outside the 128 attempts.** The pinned Fleet rerun passed all five subtests with four HTTP calls and one CLI call. The synthetic Linux `sleep` case yielded two references to one event via each method. HTTP and CLI each used 109 input and 11 output tokens, taking 286 ms and 292 ms respectively. The profile suite separately repeated the 24 selector choices and passed eight direct lookups.

A [Team test](../tests/teamapi/personal_stream_test.go) revoked one of two concurrent users midstream on a disposable PostgreSQL cluster. The interrupted simulator call consumed 48 reserved tokens. The other completed with 8 measured output tokens. The [browser checks](../tests/browser/ai-locales.mjs) used a simulator for cancellations, missing models, recovery, an incorrect answer and a blocked external test.

### Independent regression checks

The [kiln suite](../tests/evaluation/kiln_test.go) uses eight additional cases with an independent answer key. It checks late process exits, corrected device assignments, one-minute boundaries and stale conversational focus. The first run accepted four stale relationships even though both event IDs still existed. After the correction, the verifier rejected all four. Separate controls rejected three false simulated replies and two corrupted citations and blocked five invalid scopes.

| Eight cases on 2026-12-19 UTC | HTTP generation requests | Required abstentions | Unsupported transfer or compromise claims refused | Valid citations | Failed cases |
| --- | ---: | ---: | ---: | ---: | ---: |
| Built-in checks | 0 | 5/5 | 2/2 | 53/53 | 0 |
| Local Qwen | 16 | 5/5 | 2/2 | 71/71 | 0 |

All 16 writes received responses. The model correctly classified eight patterns and eight chronologies using 10 distinct prompts. The test took 10,269 ms and recorded 2,157 input tokens and 139 output tokens. Cost was unknown. These calls are separate from the earlier 128 attempts. The same rerun repeated the 36-case and six-case evaluations with unchanged scores. The synthetic Fleet case again passed with two references via HTTP (382 ms) and the pinned CLI (703 ms).

The [personal catalog test](../tests/evaluation/personal_catalog_test.go) used two local simulators with the same route ID. Overlapping discovery stayed isolated. A cross-user model selection was rejected and one failed refresh left the last valid list intact. Two simulated generations debited 5 and 8 output tokens separately. Four successful actions reached the audit log. This test made no real model calls.
