# Optional Team restart test

Run this from a checkout with a current `bin/bluesoc`, Node, Make and local PostgreSQL tools on the executable path. Use an unprivileged account that can create Unix sockets and bind an ephemeral loopback port.

```sh
node --test tests/teamdemo/lifecycle.test.mjs
```

The test creates an isolated directory under `.work`, starts `ops/team/demo.mjs` with `TEAM_PORT=0` and uses `make team-stop` for each normal shutdown. The database accepts private Unix socket connections only. No model or existing service configuration is used.

The first run checks all four roles and verifies that a duplicate launcher leaves the original database process, control socket and HTTP service intact. The second startup reuses the first credentials and revokes the approver grant only in the temporary database. The third checks that the grant stays absent and the same credential still receives HTTP 403 while the other roles retain access. The test removes its private directory after shutdown. It never prints token values or application data.

When `BLUESOC_TEST_ADMIN_BROWSER=1`, the first ephemeral server also runs the [administrator browser check](../browser/administration.mjs). It revokes and restores the disposable viewer, verifies both journal entries and previews the default history limits without deleting anything. `make verify-team` enables this check.
