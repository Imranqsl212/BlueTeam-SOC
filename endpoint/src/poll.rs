use crate::{
    collection_records_with_sample, json, resource_usage, BTreeMap, CollectionBatch, Config,
    FileState, Instant, Options, Path, PathBuf, ProcessInfo, Scope,
};

#[derive(Default)]
pub struct Metrics {
    cpu: Option<(u64, u64)>,
    memory: Option<(u64, u64)>,
    disk: Option<(u64, u64)>,
}

impl Metrics {
    fn read(_state: &Path) -> Self {
        #[cfg(target_os = "linux")]
        {
            let root = Path::new("/proc");
            Self {
                cpu: crate::linux::cpu_ticks(root),
                memory: crate::linux::memory(root),
                #[cfg(target_pointer_width = "64")]
                disk: crate::linux::disk(_state),
                #[cfg(not(target_pointer_width = "64"))]
                disk: None,
            }
        }
        #[cfg(not(target_os = "linux"))]
        Self::default()
    }

    fn fields(&self, enabled: bool) -> String {
        let mut fields = String::new();
        let mut available = 0;
        for (values, total_field, available_field) in [
            (self.cpu, "cpu_total_ticks", "cpu_idle_ticks"),
            (self.memory, "memory_total_bytes", "memory_available_bytes"),
            (self.disk, "disk_total_bytes", "disk_available_bytes"),
        ] {
            if let Some((total, value)) = values {
                fields.push_str(&format!(
                    ",\"{total_field}\":{total},\"{available_field}\":{value}"
                ));
                available += 1;
            }
        }
        let status = match available {
            0 if !enabled => "disabled",
            0 => "unavailable",
            3 => "available",
            _ => "partial",
        };
        format!(",\"metrics_visibility\":\"{status}\"{fields}")
    }
}

pub struct Sample {
    pub processes: Vec<ProcessInfo>,
    pub error: Option<String>,
    pub scope: Scope,
    pub usage: Option<(u128, u128, u64)>,
    pub logical_cpus: usize,
    pub fields: String,
    pub records: Vec<String>,
}

// Pin the first successful lookup for the lifetime of the invocation. Never
// fall back to inventory enumeration, follow descendants or adopt a reused PID.
#[derive(Default)]
pub(crate) struct SingleProcess {
    identity: Option<(u32, u64)>,
    retired: bool,
}

impl SingleProcess {
    pub fn read(
        &mut self,
        pid: u32,
        lookup: impl FnOnce(u32) -> Result<Option<ProcessInfo>, String>,
    ) -> Result<Vec<ProcessInfo>, String> {
        if self.retired || self.identity.map(|id| id.0 != pid).unwrap_or(false) {
            return Err("selected process retired, restart with a new explicit scope".into());
        }
        let mut item = match lookup(pid) {
            Ok(Some(p)) if p.pid == pid && p.start_marker != 0 => p,
            Ok(Some(_)) => {
                self.retired = true;
                return Err("invalid identity for selected PID".into());
            }
            Ok(None) => {
                self.retired = true;
                return if self.identity.is_some() {
                    // One complete empty snapshot emits the original process_exit.
                    Ok(Vec::new())
                } else {
                    Err("selected PID not found, restart with a valid scope".into())
                };
            }
            Err(err) => {
                // An access error after a good sample is not evidence of exit.
                // An initial denial leaves no identity to check on a retry.
                self.retired = self.identity.is_none();
                return Err(err);
            }
        };
        let key = (pid, item.start_marker);
        if *self.identity.get_or_insert(key) != key {
            self.retired = true;
            return Ok(Vec::new());
        }
        item.ppid = 0;
        Ok(vec![item])
    }
}

pub struct Poller {
    started: Instant,
    previous: Option<BTreeMap<String, ProcessInfo>>,
    files: BTreeMap<PathBuf, FileState>,
    sources: crate::sources::Sources,
    #[cfg(target_os = "linux")]
    linux: crate::linux::Inventory,
    #[cfg(all(target_os = "macos", not(test)))]
    single: SingleProcess,
}

impl Poller {
    pub fn new() -> Self {
        Self {
            started: Instant::now(),
            previous: None,
            files: BTreeMap::new(),
            sources: crate::sources::Sources::default(),
            #[cfg(target_os = "linux")]
            linux: crate::linux::Inventory::default(),
            #[cfg(all(target_os = "macos", not(test)))]
            single: SingleProcess::default(),
        }
    }

    fn processes(&mut self, scope: Scope) -> Result<Vec<ProcessInfo>, String> {
        if scope == Scope::None {
            return Ok(Vec::new());
        }
        // Tests use explicit synthetic samples and can never reach the
        // operating system process inventory through this path.
        if cfg!(test) {
            return Err("native process sampling disabled in tests".into());
        }
        #[cfg(target_os = "linux")]
        return self.linux.read(Path::new("/proc"), scope);
        #[cfg(all(target_os = "macos", not(test)))]
        match scope {
            Scope::Single(pid) => return self.single.read(pid, crate::process_macos),
            Scope::All => return crate::collect_processes_macos(),
            _ => {}
        }
        #[cfg(not(target_os = "linux"))]
        Err("selected process source unsupported".into())
    }

    pub fn commit(
        &mut self,
        state: &Path,
        config: &Config,
        options: &Options,
    ) -> Result<crate::AppendResult, String> {
        if options.policy.system_log.is_some() {
            self.sources.resume_log(state)?;
        }
        let records = self.poll(config, options)?;
        let mut pause =
            || crate::sleep_interruptible(std::time::Duration::from_secs(1), options.agent_pipe);
        crate::reliable::append_with_cursor(
            state,
            records,
            options.max_bytes,
            options.reliable,
            self.sources.next_cursor(),
            if options.command == crate::Command::Run {
                Some(&mut pause)
            } else {
                None
            },
        )
    }

    pub fn poll(&mut self, config: &Config, options: &Options) -> Result<Vec<String>, String> {
        let policy = &options.policy;
        if cfg!(test) && (policy.metrics || policy.network || policy.scope != Scope::None) {
            return Err("native sampling disabled in tests".into());
        }
        let (processes, error) = match self.processes(policy.scope) {
            Ok(rows) => (rows, None),
            Err(e) => (Vec::new(), Some(e)),
        };
        let metrics = if policy.metrics {
            Metrics::read(options.state.as_deref().unwrap_or(Path::new(".")))
        } else {
            Metrics::default()
        };
        let (usage, logical_cpus) = if cfg!(test) {
            (Some((1, 2, 1024)), 2)
        } else {
            (
                resource_usage(),
                std::thread::available_parallelism()
                    .map(|n| n.get())
                    .unwrap_or(1),
            )
        };
        let (visibility, records) = self.sources.read(policy, config, crate::unix_ms()?);
        let fields = format!(
            ",\"collection_profile\":{},\"process_scope\":{}{}{visibility}",
            json(policy.profile.name()),
            json(policy.scope.name()),
            metrics.fields(policy.metrics),
        );
        let sample = Sample {
            processes,
            error,
            scope: policy.scope,
            usage,
            logical_cpus,
            fields,
            records,
        };
        self.collect(config, sample, &policy.watch_files)
    }

    fn collect(
        &mut self,
        config: &Config,
        sample: Sample,
        watched: &[PathBuf],
    ) -> Result<Vec<String>, String> {
        let CollectionBatch {
            records,
            processes,
            process_complete,
        } = collection_records_with_sample(
            config,
            sample,
            self.previous.as_ref(),
            watched,
            &mut self.files,
            self.started,
        )?;
        if process_complete {
            self.previous = Some(processes);
        }
        Ok(records)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn fixture(pid: u32, start_marker: u64) -> ProcessInfo {
        ProcessInfo {
            pid,
            start_marker,
            ppid: 123,
            name: "training-worker".into(),
        }
    }

    #[test]
    fn one_pid_pins_the_start_marker_and_never_reports_a_parent_or_replacement() {
        let mut selected = SingleProcess::default();
        let first = selected
            .read(42, |pid| {
                assert_eq!(pid, 42);
                Ok(Some(fixture(pid, 600)))
            })
            .unwrap();
        assert_eq!(first.len(), 1);
        assert_eq!(first[0].ppid, 0);
        assert!(selected.read(42, |_| Err("denied".into())).is_err());
        assert_eq!(
            selected
                .read(42, |pid| Ok(Some(fixture(pid, 600))))
                .unwrap(),
            first
        );
        let gone = selected
            .read(42, |pid| Ok(Some(fixture(pid, 601))))
            .unwrap();
        assert!(gone.is_empty());
        assert!(selected
            .read(42, |_| panic!("retired PID was queried"))
            .is_err());
    }

    #[test]
    fn an_initial_missing_or_denied_pid_never_enrolls_a_later_process() {
        for result in [Ok(None), Err("denied".into()), Ok(Some(fixture(77, 100)))] {
            let mut selected = SingleProcess::default();
            assert!(selected.read(42, |_| result).is_err());
            assert!(selected
                .read(42, |_| panic!("unbound PID was queried again"))
                .is_err());
        }
    }

    #[test]
    fn report_missing_counters_without_fabricating_capacity() {
        let metrics = Metrics {
            cpu: Some((111, 2)),
            memory: None,
            disk: Some((1000, 750)),
        };
        let fields = metrics.fields(true);
        assert!(fields.contains("\"metrics_visibility\":\"partial\""));
        assert!(fields.contains("\"cpu_total_ticks\":111"));
        assert!(fields.contains("\"disk_available_bytes\":750"));
        assert!(!fields.contains("\"memory_total_bytes\""));
    }
}
