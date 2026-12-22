# Blue SOC Lite · private ARM64 preview

For the owner's private evaluation with synthetic data and authorized test machines only. This preview is unsigned. License approval and Rust attribution confirmation are pending. Do not redistribute it. The Russian guide is `RUN.ru.md` in this folder.

**Check which package you have.** These commands use the private ARM64 preview. Its Linux bundle contains `bin/bluesoc-agent` and `bin/bluesoc-endpoint`. The public Lite installer supplies the console separately. For public Lite, keep the installed data directory shown under **Connect a server**. Prepare the matching endpoint package from the same source revision as described in `docs/PLATFORMS.md`. Use its `bluesoc-setup` instructions in `docs/endpoint-install.md` instead of the private bundle paths below.

## Start locally

Compare the archive's SHA-256 with a trusted copy supplied separately before extracting it. Open a terminal in `blue-soc-lite-darwin-arm64` on Apple silicon or `blue-soc-lite-linux-arm64` on Linux ARM64. Run the matching check and stop if any file fails.

```sh
shasum -a 256 -c SHA256SUMS   # macOS
sha256sum -c SHA256SUMS       # Linux
```

Use a private account without root privileges. The console trusts local users and processes. Keep it off shared hosts and never forward its port.

```sh
umask 077
./bin/bluesoc start -home ./private
```

Open the printed `127.0.0.1` address. Choose **Try the sample** to inspect a synthetic case. Lite stores all workspaces in `./private/evidence.db`. Press **Ctrl+C** to stop. Repeat the command from this folder to reopen your data. No agent, system service or cloud connection starts by default.

## Connect a Linux ARM64 test machine

**Reconnecting devices** requires the original command. Keep the same `-home` and its `receiver` directory, `-fleet-workspace`, `-fleet-host`, the IP and port of `-fleet-listen` and the original `-fleet-indexed` setting. For `serve`, retain the same `-fleet-dir`. Switching workspaces can hide devices and interrupt delivery. Confirm the settings first.

**First setup** uses the default workspace `fleet-main` in the example below.

On the console host, stop Lite. Replace the example IP with a private interface address on this host. Use a name that resolves to it from the agent, or repeat that IP for `-fleet-host`. Allow only the test machine to reach the receiver port. Keep the address and port stable.

```sh
./bin/bluesoc start -home ./private -fleet-listen 192.168.1.10:9443 -fleet-host soc.internal
```

1. Choose **Connect a server** or **Fleet → Open fleet-main**, then **Add server**. Choose Linux, arm64, alias `lab-01` and **minimal** or **custom**. Review the scope, confirm authorization, choose **Create single-use grant**, then **Download grant**.
2. Transfer `enroll-lab-01.json` privately to the verified Linux package folder. Compare its SHA-256 on both machines over a separate trusted channel. The grant contains a secret and the receiver trust anchor. It expires in ten minutes.
3. On Linux, as the file owner, run the following commands individually. Stop on any error. Check the receiver name and certificate before enrollment. `check` connects without sending or consuming the grant.

```sh
umask 077
chmod 600 ./enroll-lab-01.json
sha256sum ./enroll-lab-01.json
./bin/bluesoc-agent check -grant ./enroll-lab-01.json
./bin/bluesoc-agent enroll -state ./device -grant ./enroll-lab-01.json
./bin/bluesoc-agent verify -state ./device
```

Remove all grant copies after enrollment. **Fleet** should show the device and a test event. Only the Linux package includes the agent and its adjacent `bin/bluesoc-endpoint` collector. Use the command for the enrolled profile.

**Minimal** sends heartbeat, device ID, alias, OS family, architecture, CPU count, collector version, uptime, CPU time and peak memory. It skips process inventory.

```sh
./bin/bluesoc-agent run -state ./device
```

**Custom** can add one deliberately launched test process to Minimal. This example records its short name, PID, start marker and observed lifecycle without its parent or children. Polling can miss short processes. Start a fresh test process each time.

```sh
sleep 45 &
APP_PID=$!
./bin/bluesoc-agent run -state ./device -process-scope single:$APP_PID
```

Press **Ctrl+C** to stop the agent. During outages it retries delivery over mutual TLS. Sampling pauses when the private 8 MiB queue fills. Gaps are possible. Use `./bin/bluesoc-agent queue -state ./device` to check pending records. If offline, check private routing, DNS, clocks, firewall and certificate status. Restart with the same state after fixing the cause.

## Optional local AI

Open **Data → Settings · AI Connections → Create AI configuration** in the target workspace. Choose **Local only** and an installed service such as Ollama on the same host. For the default local HTTP service use the loopback address `127.0.0.1` and port `11434`. No model is bundled. Choose **Download JSON**, place `blue-soc-ai.json` in `./private` and set its mode to `0600`. Restart Lite with `-ai-config ./private/blue-soc-ai.json` added to the same command. Choose **Test connection**, then select a model in **AI**. External tests require explicit approval and may incur charges.

## Back up, update or recover

Stop agents and Lite first. Use new, private directories for each backup and restore. Run each command separately and stop on errors. Skip both `cp` commands if Fleet was never enabled.

```sh
umask 077
mkdir -m 700 ./backup-01
./bin/bluesoc backup -db ./private/evidence.db -file ./backup-01/evidence.db
cp -Rp ./private/receiver ./backup-01/receiver
```

Keep the database and matching receiver directory together. They contain unredacted evidence, the registry and private keys. Protect a separate offline copy. Preserve AI settings and key files separately.

Extract and verify the new package in a fresh folder. From the old folder, use the new binary's path in place of `./bin/bluesoc` below to test a restored copy. For rollback use the old binary and a fresh restore destination.

```sh
mkdir -m 700 ./recovered
./bin/bluesoc restore -file ./backup-01/evidence.db -db ./recovered/evidence.db
cp -Rp ./backup-01/receiver ./recovered/receiver
./bin/bluesoc start -home ./recovered
```

Check a known event and its case before switching. Restoring loses changes after the snapshot, including later revocations. Stop Lite and restart the recovered copy with the original Fleet flags behind a closed firewall. Reapply missing revocations before allowing agents to reconnect. Keep only one receiver active. Upgrade both Linux agent binaries together and reuse the same private device state.

If startup fails, check directory ownership, permissions (`0700` directories, `0600` private files) and whether another instance holds the home lock. A registry mismatch requires the matching backup pair.

To remove an agent, stop it, choose **Revoke device** in Fleet, then remove its dedicated state and binaries. Delivered events remain in Lite. Keep any required evidence and backups before removing a package folder that contains private data.
