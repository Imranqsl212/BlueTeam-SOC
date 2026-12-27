# Linux agent and service · local v0.2.0-rc.3 kit

[Русский](service-input-agent.ru.md) · [Connect Fleet to a service](service-input-fleet.md)

Use an authorized Linux node, an ordinary account and a private route to a
Blue SOC Fleet 0.2.0 receiver. Keep the administration UI on loopback. This
unsigned local kit contains the Go agent and Rust collector inside
`bluesoc-setup`. Both programs use version 0.2.0 and endpoint schema 1.
The kit adds a service launcher. It is separate from public RC2 downloads.
No compiler, Node.js, Make or administrator credentials are needed.

This guide uses **Minimal** on Linux with POSIX sh, GNU coreutils and
util-linux including `flock`, `setsid` and `setpriv --pdeathsig`. Use a private
local filesystem with locking. The service sends device identity, alias,
timestamps, sequence, OS, architecture, version, source status, logical CPU
count and collector resource use. Minimal excludes process inventory, files,
logs, connections or host-wide metrics. A service heartbeat confirms contact.
It cannot establish that your website is available.

## Clean installation

Select `linux-arm64` for aarch64 or `linux-amd64` for x86_64. Use the archive
and its checksum file from your local release folder. Compare the SHA-256
with a trusted copy supplied separately. An adjacent checksum alone does not
prove who built the file. Stop at the first error. The following example
uses ARM64 from the directory containing the verified archive.

```sh
umask 077 &&
archive=blue-soc-node-linux-arm64.tar.gz &&
sha256sum -c "$archive.sha256" &&
mkdir -m 700 "$HOME/bluesoc-node" &&
tar -xzf "$archive" -C "$HOME/bluesoc-node" &&
cd "$HOME/bluesoc-node" &&
mv -T blue-soc-node-linux-arm64 kit &&
(cd kit && sha256sum -c SHA256SUMS) &&
./kit/bluesoc-setup version &&
./kit/bluesoc-setup install -dir ./tools &&
./kit/bluesoc-setup verify -dir ./tools
```

On x64, change both `linux-arm64` names to `linux-amd64`. Use a new directory.
Setup neither starts collection nor changes a service manager. The manifest
lists the SHA-256 values of both embedded programs.

## Approve delivery and check the device

In Fleet choose **Add server**, Linux, the correct architecture, a unique
alias and **Minimal**. Confirm the profile and transfer the single-use grant
privately as `enroll.json` in the working directory. It expires in ten
minutes. Never paste the token into a command. On the node, `check` verifies
TLS without sending the grant. `enroll` registers the device and sends its
registration. `verify` sends a connection test and drains pending records.
None of these steps samples processes. Run the following only after authorizing
those transfers.

```sh
cd "$HOME/bluesoc-node" &&
chmod 600 ./enroll.json &&
./tools/bluesoc-agent check -grant ./enroll.json &&
./tools/bluesoc-agent enroll -state ./device -grant ./enroll.json &&
./tools/bluesoc-agent verify -state ./device &&
./kit/bluesoc-service review ./tools ./device
```

Delete the spent grant and any transfer copies after successful enrollment.
Review the exact data notice. If you approve the Minimal profile and delivery
of any pending records, start the service explicitly.

```sh
./kit/bluesoc-service start ./tools ./device --allow-health &&
./kit/bluesoc-service status ./tools ./device
```

Wait for a fresh `endpoint_health` from this device in Fleet. To check
recovery, confirm the same scope and authorize a restart.

```sh
./kit/bluesoc-service restart ./tools ./device --allow-health
```

Confirm another fresh receipt after restart. The default interval is five seconds. Local
`supervisor=active` only describes the manager. Check delivery separately.
To show the heartbeat in Services, follow [the Fleet mapping guide](service-input-fleet.md).
That guide also covers a separate Custom enrollment for a reviewed system
export and an optional single process. A Minimal grant cannot enable them.

## Pause, diagnose and restart

```sh
./kit/bluesoc-service pause ./tools ./device &&
./kit/bluesoc-service status ./tools ./device
```

Leave it paused for as long as needed. When ready to clear the pause,
check the scope again.

```sh
./kit/bluesoc-service resume ./tools ./device &&
./kit/bluesoc-service review ./tools ./device
```

Pause persists and stops collection and delivery. Resume only clears the
local gate. A fresh start still needs `--allow-health`. On a receiver outage
the agent retries and keeps pending records locally. Its default 8 MiB queue
pauses collection at capacity. Never remove the state after a failed send.
Inspect `pending_records`, `oldest_pending_at`, `acknowledged_through` and
`pressure`. An active writer makes the report approximate. An increasing
receipt confirms progress. A zero pending count can include retained
acknowledged rows. Check the private route, certificate name, clock and
revocation status if delivery stalls.

The queue's `pressure` measures pending bytes against its configured
limit. A separate `storage=full` warning means the local filesystem has
no available blocks. Starting collection then fails. Restore writing
room without deleting device files. A delivery can reach Fleet before
the agent saves its local receipt. Preserve the queue and, only if
delivery remains authorized, retry the same records using the stopped
worker procedure below. Acknowledging a duplicate can be the correct
recovery. Verify the pending count and one new health record.

The detached manager retries an agent terminated by an abnormal signal up
to twice per invocation. A local pause or a rejected credential stops it.
For foreground diagnostics, while the device is idle and after consent,
run `./kit/bluesoc-service foreground ./tools ./device --allow-health`.
Use Ctrl+C to stop the foreground process.

Optional `agent.service` is a systemd **user** unit example for exactly the
directory layout above. It includes the approval flag. Review it first.
To use it, stop the detached service, resume without starting collection,
install a new copy as `blue-soc-agent.service` in your user unit directory
and explicitly enable it in the user manager. Use only one manager. The
detached manager alone cannot restore service across a host reboot.
User-manager startup depends on local login policy. The container exercise
covers process recovery and restart. It does not boot systemd or restart an OS.

## Optional check with one synthetic file

The separate developer exercise in `docs/service-input-build.md` uses a
fresh **Custom** grant and a dry run of the installed agent. Minimal
refuses file selection. Only `--control-record-only` authorizes the exercise
in a disposable Linux guest. The runner creates the marker there. It
accepts no host file to watch, uses no host mounts, and leaves the service
launcher and systemd unit unchanged.

Fleet gets the selected path, length, modification time and SHA-256 digest,
or a path and error. Protect these details. File contents stay local.
This exercise has no service reader. The first poll sets a Fleet baseline.
The exercise checks that an unchanged line stays quiet, a one-byte edit
raises one Fleet alert with both observation IDs, and a fresh start takes
a new baseline. Edits between polls or while stopped can go unseen.

A separate operator binding can compare one approved file already observed
by Fleet. The service receives the label and result without the path or
digests. See `docs/service-integrity.md` in the matching source checkout.

## Update, roll back or remove

Keep a private backup of the stopped device state. Before a planned update
or removal, use `pause`, then `resume`, leaving collection stopped. If delivery
is still authorized, clear any pending records.

```sh
./tools/bluesoc-agent flush -state ./device &&
./tools/bluesoc-agent queue -state ./device
```

Wait for `pending_records=0` and `approximate=false`. Keep the previous kit
and pair. Verify the new archive independently and extract it into a new
sibling directory called `upgrade`. With no active process, run the following.

```sh
(cd upgrade && sha256sum -c SHA256SUMS) &&
./upgrade/bluesoc-setup update -from ./tools -dir ./next &&
./upgrade/bluesoc-setup verify -dir ./next &&
./upgrade/bluesoc-service review ./next ./device
```

Review the replacement and pending deliveries. Start it only after approval.

```sh
./upgrade/bluesoc-service start ./next ./device --allow-health
```

After interruption, use `recover` with the same arguments as `update`.
Confirm another fresh heartbeat on the same device. Update the user unit
paths if selected. To roll back, pause and drain the new pair first, verify
the old installation, then review and explicitly start the original pair.
The service kit and RC2 use the same 0.2.0 protocol.

For removal stop and drain the active pair and disable any enabled user
unit. In Fleet revoke that exact device. Confirm revocation before removing
the programs. Run each command only for a directory installed by that kit.

```sh
./upgrade/bluesoc-setup remove -dir ./next
```

Remove the old pair separately when you no longer need it for rollback.

```sh
./kit/bluesoc-setup remove -dir ./tools
```

The separate device directory, identity, queue and server evidence remain.
Protect them as private data. If the service was revoked while disconnected,
keep the pending queue for review. Revocation prevents further delivery.
