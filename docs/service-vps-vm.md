# Check the two user services in a clean Linux VM

[Русский](service-vps-vm.ru.md)

The separate [foreground command check](../ops/service-vps/README.md)
uses an isolated container. It checks the two approved command lines,
SIGTERM, restart, mTLS and pause. It cannot establish systemd behavior or
startup after a reboot. Use the VM procedure below for the user manager.

Use a disposable VM with systemd as PID 1, a fresh unprivileged login and
a working user manager. Match both verified kits to the native CPU. Keep
the network isolated, the UI and Fleet on loopback, and use synthetic data
only. Transfer artifacts and expected hashes manually via a private directory.
Use a separate trusted channel to confirm hashes. Keep this shell open.

Follow the [VPS guide](service-vps.md) for a new local agent profile.
Register `site` and `edge` with route `/api/orders` as in the
[one-site guide](one-site.md). Follow the [node guide](service-input-agent.md)
for **Minimal**. Bind and register `linux-health` on that same service
before collection. Stop the detached panel. Leave the node
idle and unpaused. Skip automatic startup. Use the documented home layout.
Stop at any error, missing user bus, existing Blue SOC unit or unexpected
drop-in. Check the two files and both review notices.

```sh
umask 077 &&
test -n "$XDG_RUNTIME_DIR" &&
site="$HOME/bluesoc-data" &&
node="$HOME/bluesoc-node" &&
stage="$HOME/blue-soc-check" &&
units="$XDG_RUNTIME_DIR/systemd/user" &&
cd "$HOME/bluesoc-vps" &&
mkdir -m 700 "$stage" &&
cp blue-soc-vps.service "$stage/" &&
cp "$node/kit/agent.service" "$stage/blue-soc-agent.service" &&
./bluesoc-vps review "$site" &&
"$node/kit/bluesoc-service" review "$node/tools" "$node/device"
```

In the staged VPS unit, replace `REPLACE_AFTER_REVIEW` with the approved
review digest. Never use the owner token here. The agent unit contains
`--allow-health`. Confirm that scope independently. Run
[static verification](https://manpages.debian.org/bookworm/systemd/systemd-analyze.1.en.html)
and install temporary copies only in the
[user runtime directory](https://manpages.debian.org/bookworm/systemd/systemd.unit.5.en.html).

```sh
systemd-analyze --user verify "$stage/blue-soc-vps.service" "$stage/blue-soc-agent.service" &&
mkdir -p "$units" &&
(set -C && cat "$stage/blue-soc-vps.service" > "$units/blue-soc-vps.service") &&
(set -C && cat "$stage/blue-soc-agent.service" > "$units/blue-soc-agent.service") &&
systemctl --user daemon-reload &&
systemctl --user show -p FragmentPath -p DropInPaths blue-soc-vps.service blue-soc-agent.service
```

Check that both paths are exactly the copies under `$units` with no
overrides. Start the reviewed panel through the
[user manager](https://manpages.debian.org/bookworm/systemd/systemctl.1.en.html).

```sh
systemctl --user start blue-soc-vps.service
```

Wait for `./bluesoc-vps status "$site"` and a successful private login.
Append only the one-site guide's synthetic Nginx row and record its event
ID. With separate approval, start Minimal.

```sh
systemctl --user start blue-soc-agent.service
```

Wait for a new device receipt in Fleet and a matching heartbeat in
Services. Confirm the same scope before restarting.

```sh
systemctl --user restart blue-soc-agent.service &&
systemctl --user is-active blue-soc-agent.service
```

Require another fresh receipt on the same device. An active process alone
cannot prove delivery. After the queue drains, pause before restarting Lite.

```sh
"$node/kit/bluesoc-service" pause "$node/tools" "$node/device" &&
"$node/kit/bluesoc-service" status "$node/tools" "$node/device" &&
systemctl --user stop blue-soc-agent.service &&
systemctl --user restart blue-soc-vps.service
```

Check `supervisor=inactive`, `paused=true`, an empty queue and an inactive
agent unit. Wait for another panel login. The original event ID must appear
once. Confirm no new health receipts after the pause. Revoke this synthetic
device in Fleet and stop the panel.

```sh
systemctl --user stop blue-soc-vps.service &&
./bluesoc-vps status "$site"
```

Require `stopped`. Keep only a redacted report of CPU, kit hashes, unit
states, counts and outcomes. Copy it out manually via a private directory
before discarding the VM. Exclude owner secrets, grants, paths, device IDs,
logs and database files.

Record **container**, **static unit verification**, **systemd start and
restart**, and **OS reboot** separately. Mark any unexecuted check
`NOT RUN`. This exercise leaves boot and login policies alone and does
not verify startup after a reboot.
