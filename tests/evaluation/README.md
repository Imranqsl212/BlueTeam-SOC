# Offline evidence evaluation

```sh
GOCACHE=$PWD/.work/go-cache GOPROXY=off go test -count=1 -v ./tests/evaluation
```

The test drives the Lite HTTP handler in memory against a fresh temporary database. It imports six synthetic print-workshop cases under a separate process rule. The answer key stays in the test. No server listens, no model runs, and token costs are inapplicable.

Cases cover a late parent with contrasting launches, an untrusted message, DNS without file evidence, a query on another host, an ambiguous process instance and a time boundary. None establishes a transfer.

- Citation validity counts each reference, including counterevidence, against its expected position and the accessible case replay. The test also checks time bounds and missing references.
- Abstention requires explicit uncertainty and the expected evidence. A contradictory transfer claim disqualifies it. One case requires a contrasting explanation.
- Deterministic text is checked against a closed set of expected statements. Changed wording requires review. A vocabulary check flags unexpected transfer language separately. This check is unsuitable for grading free-form model responses.
- Negative controls inject an unsupported transfer claim, an unrelated citation and missing uncertainty. The scorer must reject all three.

The elapsed duration sums six `POST /api/v1/assist` inspections, including SQLite and HTTP handling. It excludes setup, import and scoring. One short run cannot establish general accuracy or performance.

## Optional local model evaluation

Use an isolated, idle Ollama instance with the installed [approved model](../../docs/local-model.md). Only this exact endpoint and tag are accepted for this test.

```sh
BLUESOC_TEST_OLLAMA=http://127.0.0.1:18434 BLUESOC_TEST_MODEL=qwen2.5-coder:1.5b \
  GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test -count=1 -v -run '^TestHeldOutLocalModel$' ./tests/evaluation
```

All six synthetic scenarios pass through the original evidence oracle before the app answers four questions per case via `POST /api/v1/questions/model`. The test checks answer text, evidence and counterevidence in order, replay scope, timestamps, audit counts and absence of simulations. HTTP errors count as failed selections. Only returned usage contributes to token counts. HTTP time sums the 24 handler calls, excluding setup and scoring.

The model sees only a question key and numbered finding categories in a fixed prompt. The 24 calls use eight distinct prompt combinations. The application supplies the evidence and wording. This measures selection and answer verification within that workflow. It cannot establish independent model reasoning over logs or free-form answer quality.

One macOS arm64 run on 2026-12-18 passed 24/24 selections with zero request errors, invalid answers or unsupported claims. All 48 expected citations were valid. All six transfer questions preserved uncertainty and the one contrasting launch was identified. The audit contained 24 verified selections and the simulation journal remained empty. Summed HTTP time was 7.068 s, including 7,022 ms of client-measured model calls. Ollama reported 1,892 input and 240 output tokens. Monetary cost was unknown. The service was already running, with no controlled cold start.
