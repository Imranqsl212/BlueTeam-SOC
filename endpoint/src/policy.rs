use crate::{next_value, Command};
use std::path::{Path, PathBuf};

pub const HELP: &str = r#"
Choose the policy for each --once or --run. Poll every 500..300000 ms (default 5000).
Rows carry device ID, alias, time and sequence. Health includes OS, architecture,
version, profile, source status, process scope, count and errors.
  --profile minimal   Default. Health with logical CPU count, collector uptime,
                      user and system CPU time and peak RAM where available.
                      No process inventory, TCP, log, package or file checks.
  --profile standard  Minimal plus process polling in a required explicit scope.
                      Includes aggregate metrics on Linux, unavailable on macOS.
  --profile advanced  Standard plus individually enabled sources below.
  --profile custom    Minimal plus only the enabled sources, including optional
                      --system-metrics or --process-scope.
  --process-scope single:PID   Linux/macOS. Only this PID. No parent or
                      descendant records. Retires on exit or detected PID reuse.
                      Restarting the collector selects the PID anew.
  --process-scope pid:PID  Linux only. Poll the named root and its descendants.
  --process-scope all      Explicitly read all visible processes on Linux or macOS.
Processes include short names, PID, start marker and scoped IDs. Parent PID is
suppressed in single mode and for the selected tree root. Other rows may expose
a parent PID even when the parent cannot be matched in the same poll.
Polling can miss short-lived processes. An exit means disappearance from scope.

Additional sources (advanced/custom only)
  Select single-link regular files outside credentials and device state.
  --watch-file FILE   Up to 64 files of 16 MiB each. Read locally on each poll.
                      Rows include path, size, modification time and SHA-256
                      or the path and an error. Used alone, this selects Custom.
  --network           Established TCP IPs, ports and transitions across the
                      Linux network namespace.
                      Independent of process scope. No packets or application data.
  --system-log FILE   Recognized export lines yield SSH results and source IP,
                      systemd unit changes and security actions. No raw lines or
                      SSH usernames.
                      Read from the beginning, then resume at the private log.cursor
                      (file identity, byte position, SHA-256 of a short suffix).
                      Review a changed, rotated or truncated log before resuming.
  --package-db FILE   Packages, versions, architectures and changes in a Debian
                      status export. Either export can describe a different host.
  --system-metrics    Linux total/idle CPU ticks, total/available RAM and storage
                      for the spool filesystem. May reflect host-wide counters.

Registered state stores identity, sequence, lock and a private JSONL spool.
No time expiry. Standalone default 1 MiB. --max-bytes sets 4096..67108864 in
state mode. Oldest complete rows roll off at capacity unless --reliable is set.
--reliable keeps pending rows and drops acknowledged rows on the next successful
append. A full queue pauses --run until delivery frees space. Gaps are possible.
Stopping loses the waiting in-memory sample. A full one-shot or oversized batch
fails without rollover in reliable mode. The agent defaults to 8 MiB.
The private log.pending file protects cursor updates across interrupted writes.
It contains the next cursor, two spool row hashes and a checksum.
--verify adds only a labeled connection test. It never samples the system.
--agent-pipe is reserved for supervised --run --reliable. Pipe closure requests stop.
Stop with SIGINT or SIGTERM. No service is installed. Removing the chosen state
directory removes its local records and identity. Delivered records are separate."#;

#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
pub enum Profile {
    #[default]
    Minimal,
    Standard,
    Advanced,
    Custom,
}

impl Profile {
    pub fn name(self) -> &'static str {
        match self {
            Self::Minimal => "minimal",
            Self::Standard => "standard",
            Self::Advanced => "advanced",
            Self::Custom => "custom",
        }
    }
}

#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
pub enum Scope {
    #[default]
    None,
    All,
    Tree(u32),
    Single(u32),
}

impl Scope {
    pub fn name(self) -> &'static str {
        match self {
            Self::None => "none",
            Self::All => "all",
            Self::Tree(_) => "tree",
            Self::Single(_) => "single",
        }
    }
}

#[derive(Debug, Default, Eq, PartialEq)]
pub struct Policy {
    pub profile: Profile,
    pub scope: Scope,
    pub metrics: bool,
    pub watch_files: Vec<PathBuf>,
    pub network: bool,
    pub system_log: Option<PathBuf>,
    pub package_db: Option<PathBuf>,
}

#[derive(Default)]
pub struct Selection {
    selected: bool,
    policy: Policy,
}

impl Selection {
    pub fn parse(
        &mut self,
        flag: &str,
        args: &mut impl Iterator<Item = String>,
    ) -> Result<(), String> {
        let policy = &mut self.policy;
        match flag {
            "--profile" if !self.selected => {
                self.selected = true;
                policy.profile = match next_value(args, flag)?.as_str() {
                    "minimal" => Profile::Minimal,
                    "standard" => Profile::Standard,
                    "advanced" => Profile::Advanced,
                    "custom" => Profile::Custom,
                    _ => {
                        return Err("choose --profile minimal, standard, advanced or custom".into())
                    }
                };
            }
            "--process-scope" if policy.scope == Scope::None => {
                let value = next_value(args, flag)?;
                policy.scope = if value == "all" {
                    Scope::All
                } else {
                    let message = "choose --process-scope single:PID, pid:PID or all";
                    let (kind, raw) = value.split_once(':').ok_or(message)?;
                    let pid = raw
                        .parse::<i32>()
                        .ok()
                        .filter(|pid| *pid > 0 && pid.to_string() == raw)
                        .ok_or(message)? as u32;
                    match kind {
                        "single" => Scope::Single(pid),
                        "pid" => Scope::Tree(pid),
                        _ => return Err(message.into()),
                    }
                };
            }
            "--system-metrics" => policy.metrics = true,
            "--network" => policy.network = true,
            "--watch-file" => {
                if policy.watch_files.len() >= 64 {
                    return Err("at most 64 explicit --watch-file values are allowed".into());
                }
                policy.watch_files.push(input_path(args, flag)?);
            }
            "--system-log" if policy.system_log.is_none() => {
                policy.system_log = Some(input_path(args, flag)?)
            }
            "--package-db" if policy.package_db.is_none() => {
                policy.package_db = Some(input_path(args, flag)?)
            }
            _ => return Err(format!("unknown or repeated option: {flag}")),
        }
        Ok(())
    }

    pub fn finish(self, command: &Command) -> Result<Policy, String> {
        let mut policy = self.policy;
        if !matches!(command, Command::Once | Command::Run) {
            if self.selected || policy != Policy::default() {
                return Err("collection options require --once or --run".into());
            }
            return Ok(policy);
        }
        let extended = policy.network || policy.system_log.is_some() || policy.package_db.is_some();
        // Preserve a previous explicit file-only selection without implicitly
        // enrolling the host into process or resource collection.
        if !self.selected
            && !policy.watch_files.is_empty()
            && !extended
            && !policy.metrics
            && policy.scope == Scope::None
        {
            policy.profile = Profile::Custom;
        }
        if (extended || !policy.watch_files.is_empty())
            && !matches!(policy.profile, Profile::Advanced | Profile::Custom)
        {
            return Err(
                "file, software, network and log sources require --profile advanced or custom"
                    .into(),
            );
        }
        match policy.profile {
            Profile::Minimal if policy.scope != Scope::None || policy.metrics => {
                return Err("minimal excludes processes and system metrics".into());
            }
            Profile::Standard | Profile::Advanced => {
                if policy.scope == Scope::None {
                    return Err(
                        "standard and advanced require explicit --process-scope single:PID, pid:PID or all"
                            .into(),
                    );
                }
                policy.metrics = true;
            }
            _ => {}
        }
        if !cfg!(target_os = "linux") && (matches!(policy.scope, Scope::Tree(_)) || policy.network)
        {
            return Err("PID tree and TCP sources require Linux".into());
        }
        if matches!(policy.scope, Scope::Single(_))
            && !cfg!(any(target_os = "macos", target_os = "linux"))
        {
            return Err("single PID selection requires Linux or macOS".into());
        }
        Ok(policy)
    }
}

fn input_path(args: &mut impl Iterator<Item = String>, flag: &str) -> Result<PathBuf, String> {
    let value = next_value(args, flag)?;
    if value.trim().is_empty() || value.len() > 4096 || value.chars().any(char::is_control) {
        return Err(format!("invalid input path for {flag}"));
    }
    let path = PathBuf::from(value);
    if restricted_source(&path) {
        return Err(format!("restricted input for {flag}"));
    }
    Ok(path)
}

// Also check the resolved name on every read. A filename alone cannot tell
// whether arbitrary content is private. The operator must review each source.
pub(super) fn restricted_source(path: &Path) -> bool {
    if ["/proc", "/dev", "/sys"]
        .iter()
        .any(|dir| path.starts_with(dir))
    {
        return true;
    }
    for part in path.components() {
        if matches!(
            part.as_os_str()
                .to_string_lossy()
                .to_ascii_lowercase()
                .as_str(),
            ".ssh"
                | ".aws"
                | "keychains"
                | ".gnupg"
                | ".azure"
                | ".kube"
                | ".docker"
                | "credentials"
                | "secrets"
        ) {
            return true;
        }
    }
    let Some(base) = path.file_name().and_then(|v| v.to_str()) else {
        return true;
    };
    let base = base.to_ascii_lowercase();
    matches!(
        base.as_str(),
        "shadow"
            | "master.passwd"
            | "identity"
            | "identity.json"
            | "grant.json"
            | "credentials.json"
            | "secrets.json"
            | "token"
            | "token.json"
            | "id_rsa"
            | "id_dsa"
            | "id_ed25519"
            | "id_ecdsa"
            | ".netrc"
            | ".npmrc"
            | ".git-credentials"
    ) || [
        ".pem", ".key", ".pfx", ".p12", ".kdbx", ".jks", ".grant", ".env", ".secret",
    ]
    .iter()
    .any(|ext| base.ends_with(ext))
        || base.starts_with(".env.")
        || (base.starts_with("enroll-") && base.ends_with(".json"))
}

#[cfg(test)]
mod tests {
    use crate::parse_args;

    #[test]
    fn reject_credential_inputs_before_access() {
        for path in [
            "example.PEM",
            ".env",
            ".env.stage",
            ".ssh/config",
            "/proc/99/stat",
            "identity.json",
            "enroll-lab.json",
        ] {
            for flag in ["--watch-file", "--system-log", "--package-db"] {
                let err = super::input_path(&mut [path.to_owned()].into_iter(), flag).unwrap_err();
                assert!(!err.contains(path));
            }
        }
    }

    #[cfg(any(target_os = "linux", target_os = "macos"))]
    #[test]
    fn a_single_pid_is_an_explicit_standalone_scope() {
        let options = parse_args(
            "--run --profile custom --process-scope single:42"
                .split_whitespace()
                .map(String::from)
                .collect(),
        )
        .unwrap();
        assert_eq!(options.policy.scope, super::Scope::Single(42));
        assert_eq!(options.policy.scope.name(), "single");
        assert!(!options.policy.metrics && !options.policy.network);
    }

    #[test]
    fn reject_implicit_collection_and_ambiguous_options() {
        for options in [
            "--run --profile standard",
            "--run --profile advanced",
            "--run --profile minimal --process-scope pid:1",
            "--run --profile minimal --watch-file file",
            "--run --profile custom --process-scope pid:0",
            "--run --profile custom --process-scope pid:01",
            "--run --profile minimal --process-scope single:1",
            "--run --profile custom --process-scope single:0",
            "--run --profile custom --process-scope single:-1",
            "--run --profile custom --process-scope single:+3",
            "--run --profile custom --process-scope single:01",
            "--run --profile custom --process-scope single:2147483648",
            "--run --profile custom --process-scope single:1 --process-scope single:2",
            "--run --profile minimal --profile custom",
            "--run --network",
            "--run --package-db status",
            "--run --system-log syslog",
            "--run --system-metrics",
            "--status --profile standard",
            "--init --process-scope pid:1",
            "--verify --watch-file file",
        ] {
            assert!(
                parse_args(options.split_whitespace().map(String::from).collect()).is_err(),
                "{options}"
            );
        }
    }
}
