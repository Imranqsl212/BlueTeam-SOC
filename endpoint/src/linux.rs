// Poll a PID tree via task children, without listing all /proc entries or
// reading unrelated process names. Tests always pass a private fixture root.
use crate::{
    decode_linux_process_name, parse_linux_stat_fields, ProcessInfo, Scope, MAX_PROCESS_SNAPSHOT,
};
use std::{
    collections::{BTreeSet, VecDeque},
    fs,
    io::{self, Read},
    os::unix::fs::MetadataExt,
    path::Path,
};

pub fn bounded(path: &Path, limit: u64) -> io::Result<Vec<u8>> {
    read_bounded(fs::File::open(path)?, limit)
}

fn read_bounded(file: fs::File, limit: u64) -> io::Result<Vec<u8>> {
    let mut data = Vec::with_capacity(limit.min(4096) as usize);
    file.take(limit + 1).read_to_end(&mut data)?;
    if data.len() as u64 > limit {
        return Err(io::Error::new(
            io::ErrorKind::InvalidData,
            "source exceeds its byte limit",
        ));
    }
    Ok(data)
}

fn process(root: &Path, pid: u32) -> Result<Option<ProcessInfo>, String> {
    read_process(root, pid, None)
}

fn read_process(
    root: &Path,
    pid: u32,
    pinned: Option<&mut Option<fs::File>>,
) -> Result<Option<ProcessInfo>, String> {
    let file = match fs::File::open(root.join(pid.to_string()).join("stat")) {
        Ok(file) => file,
        Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(None),
        Err(_) => return Err("process inventory is partial, cannot read stat".into()),
    };
    if let Some(pin) = pinned {
        // The start marker is measured in clock ticks. Keep the first procfs
        // entry open and compare the new handle before reading any new name,
        // even if a replacement process has the same PID and start tick.
        if let Some(first) = pin {
            let a = first.metadata().map_err(|_| "cannot verify selected PID")?;
            let b = file.metadata().map_err(|_| "cannot verify selected PID")?;
            if (a.dev(), a.ino()) != (b.dev(), b.ino()) {
                return Ok(None);
            }
        } else {
            *pin = Some(file.try_clone().map_err(|_| "cannot pin selected PID")?);
        }
    }
    let stat = read_bounded(file, 4096).map_err(|_| "cannot read process stat")?;
    let (ppid, start_marker) = parse_linux_stat_fields(&stat)?;
    let prefix = format!("{pid} (");
    let end = stat
        .iter()
        .rposition(|b| *b == b')')
        .ok_or("invalid stat")?;
    if !stat.starts_with(prefix.as_bytes()) || end < prefix.len() || start_marker == 0 {
        return Err("invalid process identity".into());
    }
    let name = decode_linux_process_name(&stat[prefix.len()..end]);
    if name.len() > 512 {
        return Err("process name exceeds supported length".into());
    }
    Ok(Some(ProcessInfo {
        pid,
        ppid,
        start_marker,
        name,
    }))
}

fn task_children(root: &Path, pid: u32) -> Result<Vec<u32>, String> {
    let task_root = root.join(pid.to_string()).join("task");
    let tasks = match fs::read_dir(&task_root) {
        Ok(tasks) => tasks,
        Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(Vec::new()),
        Err(_) => return Err("cannot enumerate selected process tasks".into()),
    };
    let mut children = Vec::new();
    for (count, task) in tasks.enumerate() {
        if count >= MAX_PROCESS_SNAPSHOT {
            return Err("too many tasks in the selected process".into());
        }
        let task = task.map_err(|_| "selected process task enumeration failed")?;
        let file = task.path().join("children");
        let bytes = match bounded(&file, 64 * 1024) {
            Ok(data) => data,
            Err(e) if e.kind() == io::ErrorKind::NotFound && !task.path().exists() => continue,
            Err(_) => return Err("selected process task children unavailable".into()),
        };
        for token in std::str::from_utf8(&bytes)
            .map_err(|_| "invalid child list")?
            .split_ascii_whitespace()
        {
            let child = token
                .parse::<u32>()
                .ok()
                .filter(|pid| *pid > 0)
                .ok_or("invalid child PID")?;
            if children.len() >= MAX_PROCESS_SNAPSHOT {
                return Err("too many children in selected process".into());
            }
            children.push(child);
        }
    }
    Ok(children)
}

#[derive(Default)]
pub struct Inventory {
    root_marker: Option<u64>,
    retired: bool,
    single: crate::poll::SingleProcess,
    single_stat: Option<fs::File>,
}

impl Inventory {
    pub fn read(&mut self, root: &Path, scope: Scope) -> Result<Vec<ProcessInfo>, String> {
        match scope {
            Scope::None => Ok(Vec::new()),
            Scope::All => {
                let mut out = Vec::new();
                for entry in fs::read_dir(root).map_err(|_| "cannot read process inventory")? {
                    let entry = entry.map_err(|_| "process inventory is partial")?;
                    let Ok(pid) = entry.file_name().to_string_lossy().parse::<u32>() else {
                        continue;
                    };
                    if let Some(item) = process(root, pid)? {
                        if out.len() >= MAX_PROCESS_SNAPSHOT {
                            return Err("process inventory exceeds its limit".into());
                        }
                        out.push(item);
                    }
                }
                Ok(out)
            }
            Scope::Tree(root_pid) => self.tree(root, root_pid),
            Scope::Single(pid) => self.single.read(pid, |id| {
                read_process(root, id, Some(&mut self.single_stat))
            }),
        }
    }

    fn tree(&mut self, root: &Path, root_pid: u32) -> Result<Vec<ProcessInfo>, String> {
        // Once the root exits, never follow a recycled PID during this run.
        if self.retired {
            return Err("selected PID exited, restart with a new explicit scope".into());
        }
        let mut out = Vec::new();
        let mut seen = BTreeSet::from([root_pid]);
        let mut pending = VecDeque::from([(root_pid, None)]);
        while let Some((pid, expected_parent)) = pending.pop_front() {
            let mut item = match process(root, pid) {
                Ok(Some(item)) => item,
                Ok(None) if pid == root_pid => {
                    self.retired = true;
                    return if self.root_marker.is_some() {
                        Ok(Vec::new())
                    } else {
                        Err("selected PID is unavailable, restart with a valid scope".into())
                    };
                }
                Ok(None) => continue,
                Err(e) => {
                    if self.root_marker.is_none() {
                        self.retired = true;
                    }
                    return Err(e);
                }
            };
            if let Some((ppid, start)) = expected_parent {
                if item.ppid != ppid || item.start_marker < start {
                    continue;
                }
            } else {
                if *self.root_marker.get_or_insert(item.start_marker) != item.start_marker {
                    self.retired = true;
                    return Ok(Vec::new());
                }
                item.ppid = 0; // The root's real parent is outside the selected tree.
            }
            let children = task_children(root, pid)?;
            let current = process(root, pid)?;
            if current.as_ref().map(|p| p.start_marker) != Some(item.start_marker) {
                return Err("selected process changed during poll".into());
            }
            for child in children {
                if seen.insert(child) {
                    if seen.len() > MAX_PROCESS_SNAPSHOT {
                        return Err("selected process tree exceeds its limit".into());
                    }
                    pending.push_back((child, Some((pid, item.start_marker))));
                }
            }
            out.push(item);
        }
        Ok(out)
    }
}

pub fn cpu_ticks(root: &Path) -> Option<(u64, u64)> {
    use std::io::BufRead;
    let mut line = String::new();
    io::BufReader::new(fs::File::open(root.join("stat")).ok()?.take(4096))
        .read_line(&mut line)
        .ok()?;
    if !line.ends_with('\n') {
        return None;
    }
    let mut fields = line.split_ascii_whitespace();
    if fields.next()? != "cpu" {
        return None;
    }
    // Guest counters already contribute to user and nice.
    let values = fields
        .take(8)
        .map(str::parse::<u64>)
        .collect::<Result<Vec<_>, _>>()
        .ok()?;
    let idle = values
        .get(3)?
        .checked_add(values.get(4).copied().unwrap_or(0))?;
    let total = values.iter().try_fold(0u64, |sum, n| sum.checked_add(*n))?;
    (total > 0).then_some((total, idle))
}

pub fn memory(root: &Path) -> Option<(u64, u64)> {
    let bytes = bounded(&root.join("meminfo"), 64 * 1024).ok()?;
    let text = std::str::from_utf8(&bytes).ok()?;
    let field = |key| {
        let mut fields = text
            .lines()
            .find_map(|line| line.strip_prefix(key))?
            .split_ascii_whitespace();
        let kb = fields.next()?.parse::<u64>().ok()?;
        if fields.next()? != "kB" {
            return None;
        }
        kb.checked_mul(1024)
    };
    let total = field("MemTotal:")?;
    let available = field("MemAvailable:")?;
    (available <= total && total > 0).then_some((total, available))
}

#[cfg(all(target_os = "linux", target_pointer_width = "64"))]
pub fn disk(path: &Path) -> Option<(u64, u64)> {
    use std::{ffi::CString, os::unix::ffi::OsStrExt};
    #[repr(C)]
    #[derive(Default)]
    struct StatVfs {
        block_size: u64,
        fragment_size: u64,
        blocks: u64,
        free: u64,
        available: u64,
        files: u64,
        files_free: u64,
        files_available: u64,
        filesystem: u64,
        flags: u64,
        name_max: u64,
        spare: [i32; 6],
    }
    extern "C" {
        fn statvfs(path: *const std::os::raw::c_char, result: *mut StatVfs) -> i32;
    }
    let name = CString::new(path.as_os_str().as_bytes()).ok()?;
    let mut stats = StatVfs::default();
    // SAFETY: 64-bit Linux statvfs layout, valid C string and writable result.
    if unsafe { statvfs(name.as_ptr(), &mut stats) } != 0
        || stats.blocks == 0
        || stats.available > stats.blocks
        || stats.fragment_size == 0
    {
        return None;
    }
    Some((
        stats.blocks.checked_mul(stats.fragment_size)?,
        stats.available.checked_mul(stats.fragment_size)?,
    ))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::tests::TestDir;

    fn fixture(root: &Path, pid: u32, ppid: u32, start: u64, children: &str) {
        let base = root.join(pid.to_string());
        let task = base.join("task").join(pid.to_string());
        fs::create_dir_all(&task).unwrap();
        fs::write(task.join("children"), children).unwrap();
        fs::write(
            base.join("stat"),
            format!("{pid} (worker{pid}) S {ppid} {}{start}\n", "0 ".repeat(17)),
        )
        .unwrap();
    }

    #[test]
    fn single_pid_never_reads_tasks_or_other_processes() {
        let dir = TestDir::new("single");
        let root = dir.path();
        fixture(root, 12, 8, 11, "13");
        fixture(root, 13, 12, 12, "");
        fs::write(root.join("12/task/12/children"), "invalid child list").unwrap();
        fs::write(root.join("13/stat"), "outside the selected process").unwrap();
        let mut reader = Inventory::default();
        let scope = Scope::Single(12);
        let sample = reader.read(root, scope).unwrap();
        assert_eq!(sample.len(), 1);
        assert_eq!((sample[0].pid, sample[0].ppid), (12, 0));
        fs::remove_file(root.join("12/stat")).unwrap();
        assert!(reader.read(root, scope).unwrap().is_empty());
        fixture(root, 12, 8, 77, "");
        assert!(reader.read(root, scope).is_err());
    }

    #[test]
    fn single_pid_retires_if_proc_entry_changes_within_a_clock_tick() {
        let dir = TestDir::new("same-tick");
        let root = dir.path();
        fixture(root, 12, 8, 11, "");
        let scope = Scope::Single(12);
        let mut reader = Inventory::default();
        assert_eq!(reader.read(root, scope).unwrap().len(), 1);
        // Keep the old inode alive and reuse both the number and start tick.
        fs::rename(root.join("12"), root.join("old")).unwrap();
        fixture(root, 12, 9, 11, "");
        assert!(reader.read(root, scope).unwrap().is_empty());
        assert!(reader.read(root, scope).is_err());
    }

    #[test]
    fn pid_tree_is_bounded_and_never_follows_a_reused_root() {
        let dir = TestDir::new("tree");
        let root = dir.path();
        fixture(root, 12, 8, 11, "13 14");
        fixture(root, 13, 12, 12, "15");
        fixture(root, 14, 1, 12, "");
        fixture(root, 15, 13, 13, "");
        fs::create_dir_all(root.join("99")).unwrap();
        fs::write(root.join("99/stat"), "unrelated invalid record").unwrap();
        let mut reader = Inventory::default();
        let scope = Scope::Tree(12);
        let out = reader.read(root, scope).unwrap();
        assert_eq!(
            out.iter().map(|p| p.pid).collect::<Vec<_>>(),
            vec![12, 13, 15]
        );
        assert_eq!(out[0].ppid, 0);
        assert_eq!(out[2].ppid, 13);
        fixture(root, 12, 8, 23, "13");
        assert!(reader.read(root, scope).unwrap().is_empty());
        assert!(reader.read(root, scope).is_err());
    }

    #[test]
    fn lifecycle_records_link_only_the_selected_parent_and_child() {
        use std::{collections::BTreeMap, time::Instant};
        let dir = TestDir::new("tree-events");
        let root = dir.path();
        let config = crate::Config {
            device_id: "b".repeat(32),
            alias: "tree-fixture".into(),
        };
        let mut inventory = Inventory::default();
        let scope = Scope::Tree(20);
        let mut read = |previous: Option<&BTreeMap<String, ProcessInfo>>| {
            let sample = inventory.read(root, scope).unwrap();
            crate::collection_records(
                &config,
                &sample,
                None,
                previous,
                &[],
                &mut BTreeMap::new(),
                Instant::now(),
            )
            .unwrap()
        };
        fixture(root, 20, 1, 50, "");
        let first = read(None);
        assert!(first.records[1].contains("\"kind\":\"process_observed\""));
        assert!(first.records[1].contains("\"parent\":\"\""));
        fixture(root, 20, 1, 50, "37");
        fixture(root, 37, 20, 70, "");
        let second = read(Some(&first.processes));
        assert_eq!(second.records.len(), 2);
        assert!(second.records[1].contains("\"kind\":\"process_start\""));
        assert!(second.records[1].contains(&format!("\"parent\":\"{}:20:50\"", config.device_id)));
        fixture(root, 20, 1, 50, "");
        let third = read(Some(&second.processes));
        assert_eq!(third.records.len(), 2);
        assert!(third.records[1].contains("\"kind\":\"process_exit\""));
        assert!(third.records[1].contains(&format!("\"proc\":\"{}:37:70\"", config.device_id)));
    }

    #[test]
    fn scoped_source_disappearance_and_permission_errors_are_distinct() {
        let dir = TestDir::new("tree-disappeared");
        let root = dir.path();
        let mut reader = Inventory::default();
        let scope = Scope::Tree(50);
        fixture(root, 50, 30, 100, "");
        assert_eq!(reader.read(root, scope).unwrap().len(), 1);
        fs::remove_file(root.join("50/task/50/children")).unwrap();
        assert!(reader.read(root, scope).is_err());
        fs::remove_file(root.join("50/stat")).unwrap();
        assert!(reader.read(root, scope).unwrap().is_empty());
        fixture(root, 50, 30, 100, "");
        assert!(reader.read(root, scope).is_err());
    }

    #[test]
    fn synthetic_cpu_and_memory_exclude_duplicate_guest_time_and_reject_invalid_values() {
        let dir = TestDir::new("metrics");
        let root = dir.path();
        fs::create_dir(root).unwrap();
        fs::write(
            root.join("stat"),
            "cpu  20 10 20 10 5 2 1 2 3 5\ncpu0 1 1 1 1\n",
        )
        .unwrap();
        fs::write(
            root.join("meminfo"),
            "MemTotal: 200 kB\nMemAvailable: 70 kB\n",
        )
        .unwrap();
        assert_eq!(cpu_ticks(root), Some((70, 15)));
        assert_eq!(memory(root), Some((204800, 71680)));
        fs::write(
            root.join("meminfo"),
            "MemTotal: 200 kB\nMemAvailable: 500 kB\n",
        )
        .unwrap();
        assert_eq!(memory(root), None);
    }
}
