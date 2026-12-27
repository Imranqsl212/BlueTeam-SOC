# Connect one Linux device to a service

[Русский](service-input-fleet.ru.md) · [Install the local kit](service-input-agent.md)

Use an owner-approved node and a private Fleet receiver. The agent sends
telemetry to Fleet with mutual TLS. A server worker copies selected fields
from the committed receiver journal to one service. Closing the browser
leaves both processes running.

Choose one enrollment for the node.

| Need | Enrollment and input |
| --- | --- |
| Device heartbeat only | Follow the Minimal installation. Continue to **Bind the device**. |
| Heartbeat and selected Linux activity | Follow **Custom enrollment**. Approve the system log export separately. A single process is optional. |

## Custom enrollment

Use the [installation steps](service-input-agent.md) through tool verification.
Issue a Linux **Custom** grant for a unique alias, here `shop-node`. A new
profile needs a different enrollment and fresh device state. Preserve any
earlier queue and stop any earlier worker. Never edit its profile in place.
Transfer the short-lived, single-use grant privately as `custom.json`. After
authorizing registration and a connection test, run these commands.

```sh
cd "$HOME/bluesoc-node" &&
umask 077 &&
chmod 600 ./custom.json &&
./tools/bluesoc-agent check -grant ./custom.json &&
./tools/bluesoc-agent enroll -state ./custom-device -grant ./custom.json &&
./tools/bluesoc-agent verify -state ./custom-device &&
./tools/bluesoc-agent status -state ./custom-device
```

Delete the spent grant and any transfer copies after enrollment. Give the
reported device ID to the receiver operator privately. The alias will be
visible as the service's resource name. The agent has not started collecting.

## Bind the device

An operator adds the mapping to the receiver's private `-service-inputs`
configuration, mode 600 in a private directory. Preserve all other entries.
Replace the synthetic 32-character
device ID with the exact ID from Fleet. Match `resource` to the device alias.
The example selects a single service unit on a Custom device.

```json
{
  "workspaces": ["svc-demo"],
  "inputs": [{
    "workspace": "svc-demo",
    "service": "shop",
    "environment": "lab",
    "source": "shop-node-events",
    "format": "linux",
    "resource": "shop-node",
    "fleet": {
      "workspace": "fleet-main",
      "device_id": "00112233445566778899aabbccddeeff",
      "units": ["shop.service"]
    }
  }]
}
```

* For Minimal, omit `units`, `expected_processes`, `login_outcomes` and
  `file_check`. The heartbeat is the sole observation.
* For one approved process, add `"expected_processes":["worker"]` alongside
  `resource` and replace `worker` with the permitted executable name.
* For authorized SSH outcomes add `"login_outcomes":true` inside `fleet`.
  These settings select fields from Fleet. They cannot start a collector.
* If Custom already sends file integrity observations, a separate
  `file_check` selection can compare one approved file. Review and confirm
  its label as described in `docs/service-integrity.md` in the matching
  source checkout. The system log export below does not enable file checks.
* For **Team**, use the primary indexed Team Fleet receiver. Also add
  `"admin":"transfer-owner"` inside `fleet`. Use an administrator ID with
  explicit admin rights to both workspaces in the policy and in PostgreSQL.
  Both grants are checked again in the append transaction. Omit `admin` in Lite.

Start the receiver with the same private database, registry, address and
Fleet workspace as before, plus the private configuration file. In **Add
Infrastructure** register the matching service and Linux live source.
Only new Fleet receipts after registration are eligible. Use a new source ID
after changing the selection or replacing the device. Reusing an alias alone
cannot redirect a registered source. For Minimal, confirm a fresh heartbeat
in Services. The remaining steps are for Custom.

## Approve a Custom export

Choose one regular append-only export, mode 600, in your own directory,
mode 700, outside the tools and device state. Use the canonical absolute
path without links. Export only approved lines from a trusted producer.
Exclude secrets, usernames and unrelated services **at the producer**.

Fleet can receive systemd unit changes, SSH results and source IPs, and
selected audit actions. Review the scope before allowing any of those
lines into the export. PID selection also sends a short executable name,
PID and start marker to Fleet. This setup sends health, selected unit
changes and process names, and any approved SSH outcomes to the service.
It omits IP addresses, PIDs, usernames, paths and device IDs. Each event uses the
collector's observation time. Service selection does not limit what Fleet
itself receives or retains.

For a **disposable exercise only**, create this synthetic input from the
private working directory. Use a new directory. Stop on any error.

```sh
mkdir -m 700 ./exports &&
export_file="$PWD/exports/shop.log" &&
(set -C && printf '%s\n' 'systemd[1]: Started shop.service' > "$export_file") &&
./kit/bluesoc-service review ./tools ./custom-device --system-export "$export_file"
```

Confirm the exact profile, file and any pending queue. Only after approval,
start the worker. Verify `heartbeat` and `service_start` under the selected
service and compare the times and source alias. During the exercise append
the synthetic stop line and confirm one `service_stop` across restart.

```sh
./kit/bluesoc-service start ./tools ./custom-device --allow-system-export "$export_file" &&
./kit/bluesoc-service status ./tools ./custom-device
```

Wait for the first two observations above. In this same private shell,
append the test line only to the file created for this exercise. Confirm
the same file and scope before restarting.

```sh
test "$export_file" = "$PWD/exports/shop.log" &&
test -f "$export_file" &&
test ! -L "$export_file" &&
printf '%s\n' 'systemd[1]: Stopped shop.service.' >> "$export_file"
```

After approval, restart and check the receipt in Services.

```sh
./kit/bluesoc-service restart ./tools ./custom-device --allow-system-export "$export_file"
```

For a **single approved process**, use the same review with
`--single-process PID` appended. Append `--allow-single-process PID` to
start or restart only after verifying that current numeric PID yourself.
Do not configure automatic startup for a PID selection. A worker crash
requires explicit selection again. The included systemd example is Minimal
only. Sampling can miss short-lived processes.

## Change the Team transfer administrator

Check the successor's admin rights in both workspaces first. For a planned
handoff, use the [stopped queue procedure](service-input-agent.md) on each
sender while delivery is authorized. Use its actual state directory and
confirm `pending_records=0` and `approximate=false`. Check the last
receipt in each service. Revoke the old service readers. A different admin
must revoke the outgoing actor's grants in both workspaces. Credential
expiry alone leaves those grants in place.

Update the private policy and every affected `fleet.admin` binding together.
Use a fresh source ID for each changed actor. Restart, register the readers
on the primary, then review and explicitly restart each approved sender.
The new reader starts at registration. Receipts arriving during a gap
remain in Fleet and need separate review. Restoring the same
actor's rights on an unchanged reader preserves its cursor. See
`docs/team-services-operations.md` in the source checkout.

## Pause and troubleshoot

```sh
./kit/bluesoc-service pause ./tools ./custom-device &&
./kit/bluesoc-service status ./tools ./custom-device
```

The local pause stops collection and delivery. Pausing a service source
suspends the copy from Fleet. Its cursor remains in place
and it can catch up on resume. Treat restoring Team rights similarly.
Existing evidence stays available under the workspace access policy.

Use synchronized clocks and the kit's default five-second poll interval.
For a current heartbeat, both the observation and the original Fleet
receipt must be within 30 seconds of the panel clock and of each other.
Each accepted heartbeat stays in the history. Old queued rows can arrive
after a restart without restoring current visibility. Check the next fresh
heartbeat and the local queue before treating the connection as recovered.

| Symptom | Check |
| --- | --- |
| No first event | Check enrollment, active alias and exact ID, then a fresh device heartbeat after source registration. |
| `heartbeat_overdue` | Compare the device and receiver clocks, then check the poll interval and pending deliveries. Preserve the queue. |
| `fleet_source_degraded` | Inspect export permissions, the selected PID and health visibility in Fleet. An explicit unit failure produces `service_failed`. |
| `fleet_access_denied` | Review both Team grants with the operator. |
| `fleet_device_inactive` | Check device identity, profile, certificate expiry and revocation. |
| `fleet_source_changed` | Register a new source after reviewing the new device or selection. |

The first approved start pins the file's path and identity. The collector
keeps a cursor and checks for replacement, truncation and changed preceding
bytes. Preserve the queue and cursor on error. A different export requires
a fresh enrollment. For updates or removal follow the
[kit guide](service-input-agent.md) with `./custom-device` and the approved
Custom arguments. Resume clears the pause without starting a worker.
