# Local models and question selection

Blue SOC Lite and Team answer four [case questions](review.md) using built-in checks by default. A local operator can also enable an installed Ollama model to choose one of the case's existing findings. Opening Review, importing evidence, running triage and using **Ask locally** do not invoke the model.

## Select the right startup mode

- For model-assisted case analysis, reviewer selection or synthetic trials, use [Settings · AI Connections](ai-integrations.md) and `-ai-config`. This mode supports HTTP profiles and an optional pinned CLI. It leaves the four-question model selector disabled.
- For the four-question selector, pass `-ollama`, `-model` and `-model-workspace` together to `serve`. The server also creates one local HTTP profile with an 8,192 output-token allowance for the investigation tools. The selector has a separate one-request slot and does not debit this profile.
- For a service incident only, add `-service-model-only` to the three selector flags and choose a workspace in `-service-inputs`. The [Team Services launcher](team-services-operations.md#optional-local-case-selection) supplies these settings. This mode does not register a general provider or enable Review questions.

The provider file and selector options are mutually exclusive. See the [evidence matrix](AI_MATRIX.md) for measured HTTP and CLI results.

## Using the selector

The [local startup guide](team.md) covers the `make local-model`, `make demo-llm` and `make team-llm` shortcuts. Stop only the project-managed service with `make model-stop`. If another service already holds the port, the supervisor refuses to start. It never uses a saved process ID. After an abrupt termination an abandoned control socket can block startup. Confirm that no project instance is using that socket before moving it aside. The browser check uses an isolated model-enabled Team demo. See [the six-case evaluation](../tests/evaluation/README.md) for full HTTP checks and token measurements.

1. Use a trusted Ollama service on the same machine with the exact installed tag `qwen2.5-coder:1.5b`. The app accepts only `http://127.0.0.1:PORT` with a decimal port from 1 through 65535. It does not install, pull or redistribute model weights.
2. Select one existing workspace when starting the server. For the demo and a model already listening on port 18434, run `bin/bluesoc serve -ollama http://127.0.0.1:18434 -model qwen2.5-coder:1.5b -model-workspace demo-third-export`. Restart without these three options to disable the selector. **Ask locally** remains available.
3. In **Review**, expand **Ask about this case**, select a question and inspect the numbered categories under **Optional local model**. Choose **Ask local model** for a single call. Choose **Cancel model request** to abort. After cancellation or a failed check, choose **Ask locally** to use the built-in checks.
4. Verify the cited records. The answer shows the selected model, reported input and output token counts and measured model request time. Monetary cost is unknown. A local call still uses machine resources.

## Selector data boundary

The browser sends the same four fields to the local app for either provider. They are `case_id`, `version`, `snapshot` and `question`. The model path is `POST /api/v1/questions/model`. The built-in path is `POST /api/v1/questions`.

The selector allows one request at a time for the configured workspace. Viewers cannot use the selector. The server verifies access and the current evidence before and after generation. It records the request and outcome in the local audit. A cancellation or failure ends the attempt without retrying.

The app constructs an [Ollama generate request](https://docs.ollama.com/api/generate) with a fixed prompt. The variable prompt inputs are the selected question key and the ordered finding categories. Each category has fixed question tags. The presence of an alternative finding is visible to the local service. No case IDs, citation IDs, event contents, notes, timestamps, queries, access tokens or user text enter the prompt.

| Question key | Category |
| --- | --- |
| `lineage` | Correlation |
| `contrast` | Alternative when present, otherwise Correlation |
| `gap` or `next` | Uncertainty |

The [structured output schema](https://docs.ollama.com/capabilities/structured-outputs) allows one integer index from the numbered candidates. The client rejects malformed, incomplete, duplicate, oversized and out-of-range responses. The application separately checks the selection against the expected category and evidence. It supplies the displayed wording and citations. Model prose never appears in the answer. The selector has no simulation, approval, shell, SQL or retrieval tools.

The HTTP client pins the numeric IPv4 address and port, ignores environment proxies, rejects redirects and makes one attempt. Request and response body limits are 2 KiB and 16 KiB. The deadline is ten seconds or the caller's shorter deadline. The context budget is 512 tokens, with up to 24 generated tokens. Temperature and seed are zero. Streaming and thinking are disabled. The client cannot authenticate the service listening on this port, attest model weights behind a tag or enforce how that separate process stores prompts. Use an operator-controlled local service.

## Pinned Ollama CLI

The [CLI adapter](../internal/providers/adapters/cli.go) supports only a non-interactive Homebrew Ollama 0.35.0 executable at the fixed macOS location in the source. Use the exact installed tag `qwen2.5-coder:1.5b` and the isolated, cloud-disabled service on `http://127.0.0.1:18434`. The operator must independently approve the executable SHA-256 digest. Startup and each launch verify the pin, build identity, ownership and path permissions. An absent or unsupported client cannot start.

In a private `-ai-config` profile use `kind: "ollama"`, a unique route ID, `models: ["qwen2.5-coder:1.5b"]` and `cli_sha256` containing that lowercase digest. Omit keys, remote access and the base URL. To compare with HTTP, add a second route with a different ID, the explicit HTTP origin above and no pin. The [optional developer helper](../ops/ai/local-profile.mjs) creates or checks these profiles offline. Run `node ops/ai/local-profile.mjs --help` for its options. The installed Blue SOC binary needs no Node runtime.

The adapter checks local inventory and model metadata before starting. It supplies the prompt on stdin, creates a private temporary home and uses a minimal environment. A temporary loopback gate permits one bounded JSON generation through the approved service. The gate rejects pulls. It sends only the approved generation request, without forwarding CLI-supplied tools, headers or destinations. There is no shell, interactive session, stream or retry. The 30-second limit includes preflight. Use only a trusted executable and service. Executable isolation still depends on operating-system permissions.

## Verification

Run the offline HTTP doubles and rejection tests with `go test -count=1 -skip Live ./internal/localmodel`. They use in-memory responses and open no sockets.

To exercise an already installed local model, replace the example port with the port of the isolated service. These environment variables affect only the opt-in test.

```sh
BLUESOC_TEST_OLLAMA=http://127.0.0.1:18434 \
BLUESOC_TEST_MODEL=qwen2.5-coder:1.5b \
go test -count=1 -v -run '^TestLiveOllama$' ./internal/localmodel
```

On 2026-12-18, one warm macOS arm64 run with Go 1.26.4 selected the expected index in all eight combinations of four questions and two category lists. Ollama reported 644 input tokens and 80 output tokens. The eight sequential calls took 2,391 ms in total, ranging from 281 to 390 ms each. A preceding five-call check took 2,004 ms on its first call. Monetary cost was unavailable. The test logs expected and actual indices and fails on a wrong selection or request error.

On 2026-12-19, the eight direct checks passed again with 644 input and 80 output tokens. Summed model time was 7,445 ms, including 4,357 ms on the first call. The separate six-case selector evaluation returned 24/24 correct answers and 48/48 expected citations. All six evidence-gap questions produced the required abstentions. The service reported 1,892 input and 240 output tokens. Summed HTTP handler time was 7.944 s. No monetary cost was available.

This checks a small fixed lookup task. It does not measure general reasoning or threat detection accuracy. See the [synthetic evidence evaluation](../tests/evaluation/README.md) for separate checks on citations and unsupported claims.

For an independent HTTP and CLI check, start with the approved service already running on port 18434. Set `BLUE_FLEET_TEST_CLI_SHA256` privately to the approved executable digest. Without the pin, the CLI subtest skips even if the package passes.

```sh
BLUE_FLEET_TEST_OLLAMA=1 go test -p 1 -count=1 -v -timeout 100s -run '^TestFleetLocalOllama$' ./internal/analyst
```

Confirm both `sleep` and `cli` pass. They use the same synthetic process record. The test starts no collector and does not require a real endpoint.
