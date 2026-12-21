# Endpoint spool schema 1

The collector publishes one JSON object per line. Each registered record has
`schema` (integer 1), `sequence` (a positive increasing device-local integer),
`kind`, `observed_unix_ms` (the collector's observation time), `device_id`
(32 lowercase hexadecimal characters) and `host_alias` (the operator's
display alias). The durable key is `device_id:sequence`. Do not synthesize
events for gaps after a crash or queue rollover.

## Record kinds

| Kind | Additional fields and meaning |
| --- | --- |
| `endpoint_registration` | `os`, `arch`, `collector_version`. Written during initialization. |
| `connection_test` | No extra fields. Verification adds this marker without polling. |
| `endpoint_health` | Registration fields and the health fields below. |
| `process_observed` | A process visible at the first successful poll. |
| `process_start` | A process newly visible after a previous successful poll. |
| `process_exit` | A previous identity no longer visible in scope. |
| `file_integrity_observation`, `file_integrity_change` | Initial or changed `path`, `bytes`, `modified_unix_ms` and `sha256` for an approved file. |
| `file_integrity_error` | `path` and `error`. Failure to inspect a file cannot establish deletion or tampering. |
| `network_connection` | Linux established TCP. `protocol` is `tcp`, with `src_ip`, `src_port`, `dst_ip`, `dst_port` and `change` of `observed`, `opened` or `closed`. No process association. |
| `login` | Recognized SSH log line. `service` is `sshd`, with `src_ip` and `result` of `success` or `failure`. |
| `service_change` | A recognized systemd `service` unit and `change` of `started`, `stopped` or `failed`. |
| `security_event` | `action` of `apparmor_denied`, `selinux_denied` or `audit_config_changed`. |
| `software_inventory` | `package`, `version`, `architecture` and `change` of `observed`, `installed`, `updated` or `removed`. |

The last four kinds reflect a selected log export or Debian status export.
An imported export can describe another system. Device ID identifies
the reporting collector. It cannot establish where a service ran or a package
was installed. Log observation time can differ from the original event time.
Raw log lines and file contents are excluded from these rows.

## Health and process fields

Current health rows include `logical_cpus`, `collector_uptime_ms`,
`collector_cpu_user_ms`, `collector_cpu_system_ms`, `collector_max_rss_bytes`,
`collector_resource_visibility`, `collection_profile`, `process_scope`,
`process_count`, `process_visibility`, `process_error`, `metrics_visibility`,
`network_visibility`, `security_event_visibility` and `software_visibility`.
Read visibility before interpreting a zero or missing counter. A process
error is null on success. A failed poll does not imply exits. A reported
lifecycle overflow omits transitions and resynchronizes the baseline.

Aggregate metrics, when available, arrive in pairs of `cpu_total_ticks`
and `cpu_idle_ticks`, `memory_total_bytes` and `memory_available_bytes`,
`disk_total_bytes` and `disk_available_bytes`. These can describe the whole
host or state volume. See [profile and source limits](../docs/PLATFORMS.md#local-choices).

Process rows include `name`, `pid`, `ppid`, `process_start_marker`,
`process_start_clock`, `proc` and `parent`. The identity format is
`device_id:pid:start_marker`. A matching parent in the snapshot supplies
`parent`, otherwise this is an empty string. A numeric parent PID may
still appear in broad scope. Single PID and the selected tree root have
`ppid` zero and an empty `parent`. macOS and Windows use `unix_us` and
Linux uses `boot_ticks`. Do not compare markers across devices, boots or
clock types.

## Backend ingestion contract

An append atomically replaces the spool. A read-only importer must reopen
complete snapshots, reject partial rows, durably checkpoint accepted keys
and deduplicate replay. Only the collector replaces the queue. In reliable
mode, the agent updates `ack` after acceptance and the next successful
append prunes the acknowledged prefix. This has no time-based expiry.

The [Fleet agent](../docs/endpoint-install.md) enrolls with a single-use
grant, authenticates deliveries with a device certificate over mutual TLS
and retries interrupted delivery. The server assigns the workspace and
source `authenticated-endpoint`. The [decoder](../internal/readers/endpoint.go)
rejects unexpected fields and assigns product `bluesoc-endpoint`. The server
retains converted events and originals. [Team history cleanup](../docs/team-retention.md)
preserves Fleet event evidence.

Standalone `--init` does not enroll a device. Legacy `--once --output`
uses `device_id = "unregistered"` and a time-derived sequence. It cannot
be used for authenticated ingestion.
