# Blue SOC Team on one trusted host

Team lets analysts work on the same case in separate browser sessions. Use synthetic evidence for this exercise. Keep the services on loopback and use a private, unprivileged OS account. The default `make demo` still uses only SQLite.

For an existing Team installation follow [the v1 backup and migration procedure](team-store.md#migration-and-journal-guarantees) before the first start. The application migrates PostgreSQL to v2 on startup.

## Connect an isolated Linux server

Use a new private path and an unprivileged account. The live launcher has separate storage under `.data/team-fleet` or `BLUE_TEAM_FLEET_ROOT`. Its default receiver is loopback. For a controlled exercise replace the example address with a private address on this server reachable by the authorized Linux machine.

```sh
TEAM_FLEET_LISTEN=192.168.1.10:9443 TEAM_FLEET_RULE=tests/fleetlab/benign.yml make team-fleet
```

1. Open the printed loopback UI. Enter `fleet-main` and the contents of `.data/team-fleet/credentials/admin.token`. Keep each token private. In **Fleet → Add server**, select Linux, the machine architecture and the Standard profile. Confirm scope and download the one-use grant.
2. Securely transfer the grant and matching Linux binaries. Follow the generated check, enroll and verify commands on the isolated machine. In a dedicated interactive test shell run `echo $$` and leave it open. In a second terminal set `APP_PID` to that number and run `./bluesoc-agent run -state ./device -process-scope "pid:$APP_PID" -interval 500ms`. Delete the consumed grant. The PID limits process sampling to the test shell and its descendants. Standard also includes host resource counters, so use an isolated machine. The default five-second interval can miss the four-second test process.
3. Sign in to separate browser sessions as `analyst` and `analyst2` with their respective token files. Open **Operations**. Wait for at least three `endpoint_health` samples. From the scoped test shell launch `/bin/sleep 4`. Choose **Original** on its process start. Share the link locally and compare IDs and checksums. Open the incident, compare the rule in Detection Studio and save a regression. The second analyst can run the saved test.
4. Stop the launcher with Ctrl-C. Preserve the complete stopped directory, including the private PostgreSQL cluster, projection, registry, policy and credentials. Restore a copy to a new private path on a compatible host. Compare both counts and event digests, case history, saved tests and current revocations before resuming. Keep the original untouched. The snapshot-only Team utility rejects live journals. To return to snapshot mode stop live services and use the previous separate snapshot workspace.

The live preview supports one receiver and one mutable workspace per local projection. A second UI process can use the same local file and private PostgreSQL cluster. Never share the SQLite path over a network filesystem. No AI configuration is needed. `make verify-team-fleet` exercises both UI processes, two Linux ARM64 containers and a restored copy with disposable data.

### Repeat the two-browser exercise from an agent archive

Use the macOS ARM64 lab with Chromium, the private PostgreSQL tools, Python 3.11 or newer and a local Docker Desktop context with the `rust:1.88-slim-bookworm` arm64 image already present. The Linux amd64 case also needs translation support. Supply the original archive filename and a lower-case SHA-256 from a trusted independent channel.

```sh
export ARCHIVE=/absolute/path/blue-soc-agent-linux-arm64.tar.gz
export SHA256=REPLACE_WITH_64_HEX_DIGITS
python3 -I -B ops/agent/verify_linux.py "$ARCHIVE" "$SHA256"
make verify-team-installer
```

The first command after the exports reads the bundle without running it. The last command builds a local server and relay, checks the archive, tests a checksum mismatch and a match in Fleet and passes only the verified installer to each networkless test container. The lab compares both installed binaries with the embedded manifest before enrolling. Look under `.work/shots/team-live-setup-arm64` or `.work/shots/team-live-setup-amd64` for the timings, restart, revocation and restored evidence. This exercise does not install a collector on the host.

## Start and sign in

Install the [ordinary build dependencies](quickstart/README.md) first. Add one compatible PostgreSQL installation to PATH, including `initdb`, `postgres`, `pg_isready`, `psql`, `createdb`, `pg_dump` and `pg_restore`. Tested with 14.18 on macOS ARM64 and 16.16 on Ubuntu ARM64. For the latter you may need `export PATH="/usr/lib/postgresql/16/bin:$PATH"`. Run commands at the project root.

1. Run `make team`. Open [127.0.0.1:8124](http://127.0.0.1:8124), or use the printed address with `TEAM_PORT=0 make team`.
2. Leave the workspace set to `demo-third-export`. Open `.data/team/credentials/analyst.token` locally. Paste the 64 characters into **Access token** and select **Unlock**. Keep the token out of URLs, logs, screenshots and shell arguments.
3. In **Cases → Notes**, assign an owner, add a note and save. Use another tab with `viewer.token` to see the revision and the [decision history](screenshots/team-notes.png). A viewer can see original events and private notes. See [role capabilities](access.md) for analyst, viewer, approver and admin.
4. To resolve a concurrent edit, choose **Refresh case**. The tab reads the latest revision and restores the committed owner and disposition. It retains your unsaved note in memory. Review it before submitting again. Reloading the page or choosing **Lock** clears the token and unsaved draft.
5. In another terminal, run `make team-stop` and wait for the launcher to finish. Start again with the same command and credentials to resume. For maintenance, see [paired recovery](team-recovery.md).

### Review a service monitor with a colleague

Use an isolated [Team Services workspace](team-services.md) with both grants and an eligible service case. The ordinary demo workspace is static. The analyst saves a required example, opens **Compare rules**, checks a change and submits the passing report. In a different browser context the approver opens **Tests**, reads both revisions and each saved check, then declines or separately confirms. A rejection needs a new check. The analyst's own account and an administrator cannot provide the second decision.

The decision binds the draft, live filter, evidence, test inventory, case version and relevant grants. A newer check by this author for this case supersedes an older pending proposal. Grant changes can also require rechecking. Confirmation applies to future committed positions for this service and rule ID. Review other routes covered by the same ID first. It does not modify a traffic rule or send a notification. See [scope and limits](rule-impact.md).

## Administer a workspace

Use `admin.token` in a separate tab and open **Data → Team administration**. Confirm the displayed workspace.

1. **[Access](screenshots/administration-access.png)** compares the startup policy with PostgreSQL grants. Select **Revoke**, enter a short non-sensitive reason and confirm. Use **Restore** to grant the role currently allowed by policy. **Sync role** reconciles an existing grant after a policy change. Edit the private startup policy and restart the node before switching a role. The API prevents self-edits and grants outside the policy.
2. **[Audit log](screenshots/administration-audit.png)** shows changes, operator, database user, old and new roles and reasons. Switch **Journal** to see completed cleanup batches. Pages contain up to 25 entries. Baseline rows reflect grants at upgrade. They do not reconstruct earlier activity.
3. **[History retention](screenshots/administration-retention-preview.png)** starts at 365 days and ten revisions per case for preview. You can reuse the most recent approved limits. A preview alone changes nothing. Verify a paired backup, inspect the cutoff and count, acknowledge the effect and confirm the batch. See [retention policy](team-retention.md) for precise limits.

## With the installed local model

Start `make local-model` in a separate terminal if this account already has Ollama and `qwen2.5-coder:1.5b`. This starts a separate local service at port 18434 using the account's existing model directory. It does not install weights. Leave it running while testing and stop it with Ctrl-C or run `make model-stop` in another terminal. Only the child of this checkout’s supervisor is stopped. The private service log is in `.work/inference/`. You can select an existing trusted service with `OLLAMA_ORIGIN=http://127.0.0.1:PORT` on the application start command.

Use `make team-llm` instead of `make team` or `make demo-llm` instead of `make demo`. Open **Review → Ask about this case**, inspect the preview and choose **Ask local model**. The [verified result](screenshots/team-review.png) includes token counts and timing when available. Choose **Ask locally** to use deterministic checks even when the service is unavailable. See [model bounds and data contract](local-model.md).

## Storage and access

The launcher creates `.data/team` with mode 0700. Set `BLUE_TEAM_ROOT` to an independent short private path to create an isolated exercise. Keep it set for all commands, including shutdown. Do not copy another installation into the directory.

| Item | Purpose |
| --- | --- |
| `pgdata`, `socket` | Private PostgreSQL cluster and Unix socket. No TCP listener. Local trust authentication relies entirely on the private directory and OS account. The bootstrap role creates a separate non-superuser database owner. |
| `access.json`, `credentials` | Owner-only policy and four random demo token files. The app reads only the policy with token digests. Anyone with the OS account can access all four roles and the database. |
| `evidence.db` | Dedicated SQLite snapshot with embedded demo, local audit, training, saved tests, library and simulation state. |
| `app.sock` | Project shutdown control socket while the app runs. |

PostgreSQL owns shared grants, decision state, notes and revision history. The [store contract](team-store.md) covers initialization, revocation and conflict checks. Each API request requires explicit membership in both the startup policy and the current database grants. Team disallows wildcard access, workspace creation, manual imports and rule promotion. Only the explicitly enabled receiver can append authenticated events. Do not run any Lite writer against the Team snapshot. The default snapshot profile pins normalized evidence and rule digests at startup. It does not replicate fresh events.

Access entries may include an optional UTC `expires_at` timestamp such as `2027-01-01T00:00:00Z`. Omitted expiry keeps the existing long-lived credential behavior. Replace the token digest and restart every instance before distributing a replacement credential. A [restored pair](team-recovery.md) also needs a trusted, current `team-checkpoint` value on its first startup.

Keep the local policy and PostgreSQL grants synchronized. Privileged file and database operations remain outside API authorization. Protect token and policy copies separately during [backup and recovery](team-recovery.md). History stays indefinitely until an administrator confirms a [manual cleanup](team-retention.md). Do not apply Lite retention to a Team pair. The management UI remains on loopback. Only the opt-in receiver accepts device TLS connections. No identity provider, ClickHouse or NATS deployment is included.

## Repeat the checks

For shared case work, [test 100 simultaneous users](team-hundred.md) with `make verify-team-hundred`. Use `make verify-team-hundred-soak` for ten minutes. Both exercises create their own isolated data and remove it on successful shutdown.

Run `make verify-team` for a disposable PostgreSQL cluster on a private socket, full verification, paired restore and race checks. The command creates a new directory under `/tmp` and stops its own cluster on exit. After a clean shutdown the launcher removes only its own generated test directory. A failed shutdown leaves the cluster on disk for inspection. Run the following to include the real model tests.

```sh
BLUESOC_TEST_OLLAMA=http://127.0.0.1:18434 BLUESOC_TEST_MODEL=qwen2.5-coder:1.5b make verify-team
```

The last command needs the installed model service. It exercises Go race tests, [cross-node access and version checks](../tests/teamapi/README.md), the [held-out model evaluation](../tests/evaluation/README.md) and paired restore. For offline Linux verification see [the Docker runner](linux.md). For an isolated browser run, use `BLUE_TEAM_ROOT="$PWD/.work/team-browser-test" TEAM_PORT=0 make team-llm` and substitute the printed URL in this command.

```sh
node tests/browser/team.mjs --origin http://127.0.0.1:PORT --credentials .work/team-browser-test/credentials --model
BLUE_TEAM_ROOT="$PWD/.work/team-browser-test" make team-stop
```

The browser test writes two decisions. It requires a disposable root under `.work`. Use `make team` and omit `--model` for the offline variant.
