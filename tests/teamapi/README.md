# Team HTTP integration checks

The test skips by default. To run it, use an isolated PostgreSQL test cluster with a private Unix socket, TCP disabled and a test role allowed to create databases. Set the three shell variables for that test instance. The socket directory must be an absolute path without spaces.

```sh
BLUESOC_TEST_POSTGRES="host=$SOCKET_DIR port=$TEST_PORT user=$TEST_ROLE dbname=postgres sslmode=disable" \
  GOCACHE="$PWD/.work/go-cache" GOPROXY=off go test -count=1 -race -v ./tests/teamapi
```

The test creates a random database, verifies both connection pools point to it, and removes that database during cleanup. SQLite state and synthetic policy files live in temporary directories. The app receives in-process HTTP requests. An ephemeral loopback HTTP server stands in for Ollama. No model or external service is needed.

The checks cover the intersection of local policy and PostgreSQL grants, separate Lite and Team notes, two Team nodes sharing a decision history, stale writes and refusal to join with different evidence. A role mismatch must also hide inaccessible workspace IDs and parent links. A manual review uses the PostgreSQL case revision. After another node edits that case, the next read must mark the review stale and hide it.

During a model call, the second database session revokes a grant before the test server returns a valid index. The app must discard that response. Another check closes the first node's database pool and verifies HTTP 503 responses, unchanged local notes and continued access on the other node. The PostgreSQL process stays running throughout.
