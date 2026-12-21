// Only enabled inputs are opened. Source paths, raw log messages, account
// names, package descriptions and the process owning a socket are never sent.
use crate::{json, policy::Policy, sha256, Config};
use std::{
    collections::BTreeMap,
    fs,
    io::{Read, Seek, SeekFrom},
    net::IpAddr,
    path::Path,
};

const MAX_ITEMS: usize = 4096;
const MAX_LOG_BATCH: usize = 1024 * 1024;
const MAX_LOG_LINE: usize = 16 * 1024;
const MAX_LOG_LINES: usize = 1024;

type Inventory = BTreeMap<(String, String), String>;

#[derive(Default)]
pub struct Sources {
    log: Option<Cursor>,
    log_changed: bool,
    packages: Option<Inventory>,
    #[cfg(target_os = "linux")]
    network: Option<tcp::Snapshot>,
}

impl Sources {
    pub fn resume_log(&mut self, state: &Path) -> Result<(), String> {
        if self.log.is_some() {
            return Ok(());
        }
        match crate::read_private_file(&state.join("log.cursor"), 64) {
            Ok(bytes) => self.log = Some(Cursor::decode(&bytes)?),
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
            Err(e) => return Err(format!("read log cursor: {e}")),
        }
        Ok(())
    }

    pub fn next_cursor(&mut self) -> Option<Vec<u8>> {
        if !std::mem::take(&mut self.log_changed) {
            return None;
        }
        self.log.as_ref().map(Cursor::encode)
    }

    pub fn read(
        &mut self,
        policy: &Policy,
        config: &Config,
        observed: u128,
    ) -> (String, Vec<String>) {
        let mut messages = Vec::new();
        let logs = collect(
            policy.system_log.as_deref().map(|path| {
                let (cursor, rows) = read_log(path, self.log.as_ref())?;
                self.log_changed = self.log.as_ref() != Some(&cursor);
                self.log = Some(cursor);
                Ok(rows)
            }),
            &mut messages,
        );
        let software = collect(
            policy.package_db.as_deref().map(|path| {
                let current = packages(path)?;
                let changes = package_changes(self.packages.as_ref(), &current);
                self.packages = Some(current);
                Ok(changes)
            }),
            &mut messages,
        );
        #[cfg(target_os = "linux")]
        let network = collect(
            policy.network.then(|| {
                let current = tcp::snapshot(Path::new("/proc/net"))?;
                let changes = tcp::changes(self.network.as_ref(), &current);
                self.network = Some(current);
                Ok(changes)
            }),
            &mut messages,
        );
        #[cfg(not(target_os = "linux"))]
        let network = "disabled";
        let visibility = format!(
            r#","network_visibility":"{network}","security_event_visibility":"{logs}","software_visibility":"{software}""#
        );
        let device = json(&config.device_id);
        let alias = json(&config.alias);
        let rows = messages.into_iter().map(|fields| {
            format!(r#"{{"schema":1,"observed_unix_ms":{observed},"device_id":{device},"host_alias":{alias},{fields}}}"#)
        }).collect();
        (visibility, rows)
    }
}

fn collect(sample: Option<Result<Vec<String>, ()>>, rows: &mut Vec<String>) -> &'static str {
    match sample {
        None => "disabled",
        Some(Err(())) => "error",
        Some(Ok(batch)) => {
            rows.extend(batch);
            "polling"
        }
    }
}

pub(super) fn open_regular(path: &Path) -> Result<fs::File, ()> {
    let before = fs::symlink_metadata(path).map_err(|_| ())?;
    if !before.is_file() || crate::policy::restricted_source(path) {
        return Err(());
    }
    let resolved = fs::canonicalize(path).map_err(|_| ())?;
    if crate::policy::restricted_source(&resolved) {
        return Err(());
    }
    let mut options = fs::OpenOptions::new();
    options.read(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.custom_flags(crate::o_nofollow());
    }
    let file = options.open(&resolved).map_err(|_| ())?;
    let after = file.metadata().map_err(|_| ())?;
    if !after.is_file() || fs::canonicalize(path).map_err(|_| ())? != resolved {
        return Err(());
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::MetadataExt;
        if before.dev() != after.dev()
            || before.ino() != after.ino()
            || before.nlink() != 1
            || after.nlink() != 1
        {
            return Err(());
        }
    }
    Ok(file)
}

// Recheck the start of each batch against the last consumed bytes. A
// rotation, truncation or changed anchor requires explicit operator review.
#[derive(Eq, PartialEq)]
pub(super) struct Cursor {
    identity: (u64, u64),
    offset: u64,
    anchor: [u8; 32],
}

impl Cursor {
    fn encode(&self) -> Vec<u8> {
        let mut data = Vec::from(*b"log1");
        for number in [self.identity.0, self.identity.1, self.offset] {
            data.extend_from_slice(&number.to_be_bytes());
        }
        data.extend_from_slice(&self.anchor);
        data
    }

    pub(super) fn decode(bytes: &[u8]) -> Result<Self, String> {
        if bytes.len() != 60 || !bytes.starts_with(b"log1") {
            return Err("invalid log cursor, source has not been advanced".into());
        }
        let number = |at: usize| u64::from_be_bytes(bytes[at..at + 8].try_into().unwrap());
        Ok(Self {
            identity: (number(4), number(12)),
            offset: number(20),
            anchor: bytes[28..].try_into().unwrap(),
        })
    }
}

fn anchor(file: &mut fs::File, offset: u64) -> Result<[u8; 32], ()> {
    let count = offset.min(4096);
    file.seek(SeekFrom::Start(offset - count)).map_err(|_| ())?;
    let mut bytes = vec![0; count as usize];
    file.read_exact(&mut bytes).map_err(|_| ())?;
    Ok(sha256(&bytes))
}

fn read_log(path: &Path, previous: Option<&Cursor>) -> Result<(Cursor, Vec<String>), ()> {
    let mut file = open_regular(path)?;
    let meta = file.metadata().map_err(|_| ())?;
    #[cfg(unix)]
    let identity = {
        use std::os::unix::fs::MetadataExt;
        (meta.dev(), meta.ino())
    };
    #[cfg(not(unix))]
    let identity = (0, 0);
    let mut offset = 0;
    if let Some(old) = previous {
        if old.identity != identity {
            return Err(());
        }
        if old.offset > meta.len() || old.anchor != anchor(&mut file, old.offset)? {
            return Err(());
        }
        offset = old.offset;
    }
    let mut data = Vec::new();
    Read::by_ref(&mut file)
        .take(MAX_LOG_BATCH as u64)
        .read_to_end(&mut data)
        .map_err(|_| ())?;
    let mut rows = Vec::new();
    for line in data.split_inclusive(|c| *c == b'\n').take(MAX_LOG_LINES) {
        if !line.ends_with(b"\n") {
            if line.len() > MAX_LOG_LINE {
                return Err(());
            }
            break;
        }
        if line.len() > MAX_LOG_LINE {
            return Err(());
        }
        let text = std::str::from_utf8(line).map_err(|_| ())?;
        if let Some(event) = system_event(text.trim_end()) {
            rows.push(event);
        }
        offset += line.len() as u64;
    }
    let cursor = Cursor {
        identity,
        offset,
        anchor: anchor(&mut file, offset)?,
    };
    Ok((cursor, rows))
}

fn system_event(line: &str) -> Option<String> {
    // Match the sender at the end of a short syslog prefix, never an
    // arbitrary mention in the message or an attacker-controlled user name.
    let (prefix, message) = line.split_once(": ")?;
    let mut header = prefix.split_ascii_whitespace();
    let sender = header.next_back()?;
    if !matches!(header.count(), 0 | 2 | 4) {
        return None;
    }
    let sender = match sender.split_once('[') {
        Some((name, pid)) => {
            pid.strip_suffix(']')?.parse::<u32>().ok()?;
            name
        }
        None => sender,
    };
    match sender {
        "sshd" | "sshd-session" => {
            let mut tokens = message.split_ascii_whitespace();
            let result = match tokens.next()? {
                "Accepted" => "success",
                "Failed" => "failure",
                _ => return None,
            };
            let method = tokens.next()?;
            if !matches!(
                method,
                "password" | "publickey" | "keyboard-interactive/pam" | "none"
            ) || tokens.next()? != "for"
            {
                return None;
            }
            let (_, remote) = message.rsplit_once(" from ")?;
            let mut fields = remote.split_ascii_whitespace();
            let address = fields.next()?.parse::<IpAddr>().ok()?;
            if fields.next()? != "port" {
                return None;
            }
            fields.next()?.parse::<u16>().ok()?;
            Some(format!(
                r#""kind":"login","service":"sshd","result":"{result}","src_ip":"{address}""#
            ))
        }
        "systemd" => {
            let mut words = message.split_ascii_whitespace();
            let first = words.next()?;
            let (change, unit) = match first {
                "Started" => ("started", words.next()?),
                "Stopped" => ("stopped", words.next()?),
                "Failed" if words.next()? == "to" && words.next()? == "start" => {
                    ("failed", words.next()?)
                }
                _ if message.contains(": Failed with result ") => {
                    ("failed", first.trim_end_matches(':'))
                }
                _ => return None,
            };
            let unit = unit.trim_end_matches('.');
            if unit == ".service"
                || !unit.ends_with(".service")
                || unit.len() > 256
                || !unit
                    .bytes()
                    .all(|b| b.is_ascii_alphanumeric() || b"@.-_:".contains(&b))
            {
                return None;
            }
            Some(format!(
                r#""kind":"service_change","service":{},"change":"{change}""#,
                json(unit)
            ))
        }
        "audit" | "kernel" | "auditd" => {
            let action = if message.contains(r#"apparmor="DENIED""#) {
                "apparmor_denied"
            } else if message.contains("avc:")
                && message
                    .split_ascii_whitespace()
                    .any(|token| token == "denied")
            {
                "selinux_denied"
            } else if message
                .split_ascii_whitespace()
                .any(|token| matches!(token, "type=CONFIG_CHANGE" | "type=1305"))
            {
                "audit_config_changed"
            } else {
                return None;
            };
            Some(format!(r#""kind":"security_event","action":"{action}""#))
        }
        _ => None,
    }
}

fn packages(path: &Path) -> Result<Inventory, ()> {
    let file = open_regular(path)?;
    const MAX_BYTES: u64 = 16 * 1024 * 1024;
    let before = file.metadata().map_err(|_| ())?;
    if before.len() > MAX_BYTES {
        return Err(());
    }
    let mut text = String::new();
    file.take(MAX_BYTES + 1)
        .read_to_string(&mut text)
        .map_err(|_| ())?;
    let after = fs::metadata(path).map_err(|_| ())?;
    if text.len() as u64 != before.len()
        || before.len() != after.len()
        || before.modified().ok() != after.modified().ok()
    {
        return Err(());
    }
    // Empty or partial exports are not reliable evidence of mass removal.
    if text.trim().is_empty() || !text.ends_with('\n') {
        return Err(());
    }
    let mut inventory = Inventory::new();
    for stanza in text.split("\n\n").filter(|s| !s.trim().is_empty()) {
        let get = |key: &str| {
            let mut values = stanza.lines().filter_map(|line| line.strip_prefix(key));
            let value = values.next().ok_or(())?.trim();
            if values.next().is_some() || value.is_empty() || value.len() > 256 {
                return Err(());
            }
            Ok(value)
        };
        let name = get("Package: ")?;
        let status = get("Status: ")?;
        if !status.ends_with(" ok installed") {
            continue;
        }
        let arch = get("Architecture: ")?;
        let version = get("Version: ")?;
        if ![name, arch, version].iter().all(|value| {
            value
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b".+:~-_".contains(&b))
        }) {
            return Err(());
        }
        if inventory
            .insert((name.to_owned(), arch.to_owned()), version.to_owned())
            .is_some()
            || inventory.len() > MAX_ITEMS
        {
            return Err(());
        }
    }
    Ok(inventory)
}

fn package_changes(previous: Option<&Inventory>, current: &Inventory) -> Vec<String> {
    let mut rows = Vec::new();
    let event = |(name, arch): &(String, String), version: &str, change: &str| {
        format!(
            r#""kind":"software_inventory","package":{},"architecture":{},"version":{},"change":"{change}""#,
            json(name),
            json(arch),
            json(version)
        )
    };
    for (key, version) in current {
        let change = match previous.map(|p| p.get(key)) {
            None => "observed",
            Some(None) => "installed",
            Some(Some(old)) if old != version => "updated",
            _ => continue,
        };
        rows.push(event(key, version, change));
    }
    if let Some(old) = previous {
        for (key, version) in old {
            if !current.contains_key(key) {
                rows.push(event(key, version, "removed"));
            }
        }
    }
    rows
}

#[cfg(any(target_os = "linux", test))]
mod tcp {
    use super::*;
    use std::{
        collections::BTreeSet,
        net::{Ipv4Addr, Ipv6Addr},
    };
    type Endpoint = (IpAddr, u16);
    pub(super) type Snapshot = BTreeSet<(Endpoint, Endpoint)>;

    fn endpoint(token: &str, ipv6: bool) -> Option<Endpoint> {
        let (address, port) = token.split_once(':')?;
        if !address.is_ascii() || port.len() != 4 || address.len() != if ipv6 { 32 } else { 8 } {
            return None;
        }
        let port = u16::from_str_radix(port, 16).ok().filter(|p| *p > 0)?;
        let mut bytes = [0; 16];
        for (index, chunk) in address.as_bytes().chunks_exact(8).enumerate() {
            let word = u32::from_str_radix(std::str::from_utf8(chunk).ok()?, 16).ok()?;
            bytes[index * 4..index * 4 + 4].copy_from_slice(&word.to_ne_bytes());
        }
        let ip = if ipv6 {
            IpAddr::V6(Ipv6Addr::from(bytes))
        } else {
            IpAddr::V4(Ipv4Addr::new(bytes[0], bytes[1], bytes[2], bytes[3]))
        };
        Some((ip, port))
    }

    pub(super) fn snapshot(root: &Path) -> Result<Snapshot, ()> {
        let mut connections = Snapshot::new();
        for (file, ipv6) in [("tcp", false), ("tcp6", true)] {
            let data = match crate::linux::bounded(&root.join(file), 2 << 20) {
                Ok(data) => data,
                Err(e) if ipv6 && e.kind() == std::io::ErrorKind::NotFound => continue,
                Err(_) => return Err(()),
            };
            let mut lines = std::str::from_utf8(&data).map_err(|_| ())?.lines();
            let header = lines.next().ok_or(())?;
            if !header.contains("local_address") || !header.contains("st") {
                return Err(());
            }
            for line in lines {
                let mut columns = line.split_ascii_whitespace().skip(1);
                let source = columns.next().ok_or(())?;
                let destination = columns.next().ok_or(())?;
                let state = columns.next().ok_or(())?;
                if u8::from_str_radix(state, 16).map_err(|_| ())? != 1 {
                    continue;
                }
                connections.insert((
                    endpoint(source, ipv6).ok_or(())?,
                    endpoint(destination, ipv6).ok_or(())?,
                ));
                if connections.len() > MAX_ITEMS {
                    return Err(());
                }
            }
        }
        Ok(connections)
    }

    pub(super) fn changes(previous: Option<&Snapshot>, current: &Snapshot) -> Vec<String> {
        let event = |((src, src_port), (dst, dst_port)): &(Endpoint, Endpoint), change: &str| {
            format!(
                r#""kind":"network_connection","protocol":"tcp","src_ip":"{src}","src_port":{src_port},"dst_ip":"{dst}","dst_port":{dst_port},"change":"{change}""#
            )
        };
        let Some(old) = previous else {
            return current.iter().map(|item| event(item, "observed")).collect();
        };
        current
            .difference(old)
            .map(|item| event(item, "opened"))
            .chain(old.difference(current).map(|item| event(item, "closed")))
            .collect()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{prepare_state_dir, tests::TestDir};
    use std::io::Write;

    #[test]
    fn selected_log_records_only_projected_fields_and_holds_partial_rows() {
        let dir = TestDir::new("log-projection");
        let root = dir.path();
        prepare_state_dir(root).unwrap();
        let path = root.join("sample.log");
        fs::write(&path, concat!(
            "Nov 18 01:03:04 fiction sshd[20]: Accepted publickey for DEMO_ACCOUNT from 192.0.2.10 port 7850 ssh2: PRIVATE_LABEL\n",
            "sshd[21]: Failed password for invalid user DEMO_ACCOUNT from 2001:db8::1 port 10002 ssh2\n",
            "ignored[4]: sshd[3]: Accepted password for DEMO_ACCOUNT from 192.0.2.100 port 555 ssh2\n",
            "systemd[1]: Started number-games.service - PRIVATE_LABEL\n",
            "systemd[1]: Stopped number-games.service.\n",
            "systemd[1]: number-games.service: Failed with result 'exit-code'.\n",
            "kernel: audit: type=1400 apparmor=\"DENIED\" profile=\"PRIVATE_LABEL\"\n",
            "audit: type=1400 avc: denied { open } PRIVATE_LABEL\n",
            "audit: type=CONFIG_"
        )).unwrap();
        let (cursor, batch) = read_log(&path, None).unwrap();
        assert_eq!(batch.len(), 7);
        assert!(batch[0].contains("\"result\":\"success\""));
        assert!(batch[1].contains("\"result\":\"failure\""));
        assert!(batch[1].contains("\"src_ip\":\"2001:db8::1\""));
        assert!(batch[2].contains("\"change\":\"started\""));
        assert!(batch[3].contains("\"change\":\"stopped\""));
        assert!(batch[4].contains("\"change\":\"failed\""));
        assert!(batch[5].contains("apparmor_denied"));
        assert!(batch[6].contains("selinux_denied"));
        let all = batch.join("");
        for forbidden in ["DEMO_ACCOUNT", "PRIVATE_LABEL", "password", "192.0.2.100"] {
            assert!(!all.contains(forbidden));
        }
        assert!(read_log(&path, Some(&cursor)).unwrap().1.is_empty());
        fs::OpenOptions::new()
            .append(true)
            .open(&path)
            .unwrap()
            .write_all(b"CHANGE\n")
            .unwrap();
        let (next, next_rows) = read_log(&path, Some(&cursor)).unwrap();
        assert_eq!(next_rows.len(), 1);
        assert!(next_rows[0].contains("audit_config_changed"));
        fs::write(&path, "replacement\n").unwrap();
        assert!(read_log(&path, Some(&next)).is_err());
    }

    fn package(name: &str, version: &str) -> String {
        format!("Package: {name}\nStatus: install ok installed\nVersion: {version}\nArchitecture: arm64\nDescription: EXCLUDED_DETAILS\n\n")
    }

    #[test]
    fn software_snapshot_is_ordered_and_corrupt_input_cannot_invent_removals() {
        let dir = TestDir::new("package-projection");
        let root = dir.path();
        prepare_state_dir(root).unwrap();
        let path = root.join("status");
        let policy = Policy {
            package_db: Some(path.clone()),
            ..Policy::default()
        };
        let mut sources = Sources::default();
        let config = Config {
            alias: "lab-unit".into(),
            device_id: "4".repeat(32),
        };
        fs::write(&path, package("beta", "1.2") + &package("alpha", "1.0")).unwrap();
        let (fields, initial) = sources.read(&policy, &config, 1000);
        assert!(fields.contains("\"software_visibility\":\"polling\""));
        assert_eq!(initial.len(), 2);
        assert!(initial[0].contains("\"package\":\"alpha\""));
        assert!(initial[1].contains("\"change\":\"observed\""));
        assert!(!initial.join("").contains("EXCLUDED_DETAILS"));
        assert!(sources.read(&policy, &config, 1001).1.is_empty());
        fs::write(&path, "truncated").unwrap();
        let (fields, during_error) = sources.read(&policy, &config, 1002);
        assert!(fields.contains("\"software_visibility\":\"error\""));
        assert!(during_error.is_empty());
        fs::write(&path, package("gamma", "3.0") + &package("alpha", "1.1")).unwrap();
        let (_, changes) = sources.read(&policy, &config, 1003);
        assert_eq!(changes.len(), 3);
        for change in ["updated", "installed", "removed"] {
            assert!(changes
                .iter()
                .any(|row| row.contains(&format!("\"change\":\"{change}\""))));
        }
    }

    #[test]
    fn tcp_inventory_records_established_ipv4_ipv6_and_transitions_only() {
        let dir = TestDir::new("tcp");
        let root = dir.path();
        prepare_state_dir(root).unwrap();
        let header = "sl local_address rem_address st tx_queue\n";
        let ip = |addr| format!("{:08X}", u32::from_ne_bytes(addr));
        let first = format!(
            "0: {}:04D2 {}:01BB 01 PRIVATE_FIELDS\n",
            ip([192, 0, 2, 40]),
            ip([192, 0, 2, 41])
        );
        let listener = "1: 00000000:02A4 00000000:0000 0A EXCLUDED\n";
        fs::write(root.join("tcp"), header.to_owned() + &first + listener).unwrap();
        let old = tcp::snapshot(root).unwrap();
        let baseline = tcp::changes(None, &old);
        assert_eq!(baseline.len(), 1);
        assert!(baseline[0].contains("\"src_ip\":\"192.0.2.40\""));
        assert!(baseline[0].contains("\"dst_port\":443"));
        assert!(!baseline[0].contains("PRIVATE_FIELDS"));
        fs::write(root.join("tcp"), header).unwrap();
        let tail = ip([0, 0, 0, 1]);
        let addr = format!("000000000000000000000000{tail}");
        fs::write(
            root.join("tcp6"),
            format!("{header}0: {addr}:04D2 {addr}:01BB 01\n"),
        )
        .unwrap();
        let current = tcp::snapshot(root).unwrap();
        let changes = tcp::changes(Some(&old), &current);
        assert_eq!(changes.len(), 2);
        assert!(changes[0].contains("opened"));
        assert!(changes[0].contains("::1"));
        assert!(changes[1].contains("closed"));
        fs::write(root.join("tcp6"), format!("{header}0: missing\n")).unwrap();
        assert!(tcp::snapshot(root).is_err());
    }
}
