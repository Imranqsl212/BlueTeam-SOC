use std::{
    collections::BTreeSet,
    ffi::OsString,
    fs,
    path::{Path, PathBuf},
    process::{Command, Output},
    sync::atomic::{AtomicU64, Ordering},
};

static TEST_ID: AtomicU64 = AtomicU64::new(0);
const SPOOL_CAP: &str = "4096";

struct TestDir(PathBuf);

impl TestDir {
    fn new(label: &str) -> Self {
        let path = std::env::temp_dir().join(format!(
            "bluesoc-endpoint-cli-{label}-{}-{}",
            std::process::id(),
            TEST_ID.fetch_add(1, Ordering::Relaxed)
        ));
        fs::create_dir(&path).expect("create a fresh test directory");
        Self(path)
    }
}

impl Drop for TestDir {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

fn run(args: impl IntoIterator<Item = OsString>) -> Output {
    let args: Vec<_> = args.into_iter().collect();
    // The binary invoked by integration tests is a production build. Only
    // non-sampling actions are ever executed against the developer's machine.
    assert!(args
        .iter()
        .all(|option| option != "--once" && option != "--run"));
    Command::new(env!("CARGO_BIN_EXE_bluesoc-endpoint"))
        .args(args)
        .output()
        .expect("run endpoint collector")
}

fn text(output: &Output) -> (String, String) {
    (
        String::from_utf8(output.stdout.clone()).expect("stdout is UTF-8"),
        String::from_utf8(output.stderr.clone()).expect("stderr is UTF-8"),
    )
}

fn success(output: Output) -> String {
    let (stdout, stderr) = text(&output);
    assert!(
        output.status.success(),
        "collector failed with {:?}: {stderr}",
        output.status.code()
    );
    assert!(
        stderr.is_empty(),
        "successful command wrote stderr: {stderr}"
    );
    stdout
}

fn args(command: &str, state: &Path) -> Vec<OsString> {
    vec![
        OsString::from(command),
        OsString::from("--state"),
        state.as_os_str().to_owned(),
        OsString::from("--max-bytes"),
        OsString::from(SPOOL_CAP),
    ]
}

fn number_field(document: &str, name: &str) -> u64 {
    let needle = format!("\"{name}\":");
    let tail = document
        .split_once(&needle)
        .unwrap_or_else(|| panic!("missing {name} in {document:?}"))
        .1;
    let digits: String = tail.chars().take_while(char::is_ascii_digit).collect();
    assert!(!digits.is_empty(), "missing numeric {name} in {document:?}");
    digits.parse().expect("numeric JSON field")
}

fn string_field(document: &str, name: &str) -> String {
    let needle = format!("\"{name}\":\"");
    let tail = document
        .split_once(&needle)
        .unwrap_or_else(|| panic!("missing {name} in {document:?}"))
        .1;
    tail.split_once('"')
        .unwrap_or_else(|| panic!("unterminated {name} in {document:?}"))
        .0
        .to_string()
}

fn spool_sequences(spool: &str) -> Vec<u64> {
    assert!(spool.ends_with('\n'), "spool ended with a partial record");
    let mut sequences = Vec::new();
    for line in spool.lines() {
        assert!(
            line.starts_with('{') && line.ends_with('}'),
            "spool contains a malformed boundary: {line:?}"
        );
        sequences.push(number_field(line, "sequence"));
    }
    assert!(!sequences.is_empty(), "collector produced an empty spool");
    sequences
}

#[test]
fn registered_cli_keeps_private_bounded_monotonic_state() {
    let root = TestDir::new("lifecycle");
    let marker = "ARGUMENT_MARKER_MUST_NOT_ENTER_TELEMETRY";
    let state = root.0.join(marker);

    let mut init = args("--init", &state);
    init.extend([
        OsString::from("--device-alias"),
        OsString::from("synthetic-host"),
    ]);
    let initialized = success(run(init));
    assert!(initialized.contains("\"state\":\"initialized\""));
    let device_id = string_field(&initialized, "device_id");
    assert_eq!(device_id.len(), 32);

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        assert_eq!(
            fs::metadata(&state)
                .expect("state metadata")
                .permissions()
                .mode()
                & 0o777,
            0o700
        );
        for name in ["device.conf", "sequence", "spool.jsonl", "collector.lock"] {
            assert_eq!(
                fs::metadata(state.join(name))
                    .unwrap_or_else(|error| panic!("{name} metadata: {error}"))
                    .permissions()
                    .mode()
                    & 0o777,
                0o600,
                "{name} is not private"
            );
        }
    }

    let first_receipt = success(run(args("--verify", &state)));
    assert!(first_receipt.contains("\"state\":\"connection_test\""));
    assert!(first_receipt.contains("\"dropped_records\":"));
    assert!(number_field(&first_receipt, "spool_bytes") <= 4096);

    let first_spool = fs::read_to_string(state.join("spool.jsonl")).expect("read first spool");
    assert!(first_spool.len() <= 4096);
    assert!(!first_spool.contains(marker));
    assert!(first_spool.contains("\"kind\":\"connection_test\""));
    assert!(!first_spool.contains("process_"));
    assert!(!first_spool.contains("endpoint_health"));
    assert!(!first_spool.contains(&state.to_string_lossy().to_string()));
    let first_sequences = spool_sequences(&first_spool);
    assert_eq!(
        first_sequences
            .iter()
            .copied()
            .collect::<BTreeSet<_>>()
            .len(),
        first_sequences.len(),
        "spool reused a sequence"
    );
    assert!(first_sequences.windows(2).all(|pair| pair[0] < pair[1]));
    for line in first_spool.lines() {
        assert!(line.contains(&format!("\"device_id\":\"{device_id}\"")));
        assert!(!line.contains("command_line"));
        assert!(!line.contains("argv"));
    }

    let first_status = success(run(args("--status", &state)));
    let second_status = success(run(args("--status", &state)));
    assert_eq!(
        first_status, second_status,
        "status mutated collector state"
    );
    assert!(first_status.contains("\"state\":\"ready\""));
    assert_eq!(string_field(&first_status, "device_id"), device_id);
    assert_eq!(number_field(&first_status, "spool_cap_bytes"), 4096);
    assert_eq!(
        number_field(&first_status, "spool_records") as usize,
        first_sequences.len()
    );
    let reserved_before = number_field(&first_status, "sequence");
    assert!(reserved_before >= *first_sequences.last().expect("last sequence"));

    let second_receipt = success(run(args("--verify", &state)));
    assert!(number_field(&second_receipt, "spool_bytes") <= 4096);
    let final_status = success(run(args("--status", &state)));
    let reserved_after = number_field(&final_status, "sequence");
    assert!(reserved_after > reserved_before, "sequence did not advance");
    assert_eq!(string_field(&final_status, "device_id"), device_id);

    let final_spool = fs::read_to_string(state.join("spool.jsonl")).expect("read final spool");
    let final_sequences = spool_sequences(&final_spool);
    assert_eq!(
        final_sequences
            .iter()
            .copied()
            .collect::<BTreeSet<_>>()
            .len(),
        final_sequences.len(),
        "final spool reused a sequence"
    );
    assert!(final_sequences.windows(2).all(|pair| pair[0] < pair[1]));
    assert!(final_sequences
        .iter()
        .all(|sequence| *sequence <= reserved_after));
}

#[cfg(unix)]
#[test]
fn cli_rejects_permissive_state_and_invalid_arguments() {
    use std::os::unix::fs::PermissionsExt;

    let root = TestDir::new("invalid");
    let state = root.0.join("permissive");
    fs::create_dir(&state).expect("create permissive state");
    fs::set_permissions(&state, fs::Permissions::from_mode(0o755)).expect("set permissive mode");
    let mut init = args("--init", &state);
    init.extend([
        OsString::from("--device-alias"),
        OsString::from("synthetic-host"),
    ]);
    let output = run(init);
    let (stdout, stderr) = text(&output);
    assert_eq!(output.status.code(), Some(2));
    assert!(stdout.is_empty());
    assert!(stderr.contains("exclude group/other access"));
    assert!(!state.join("device.conf").exists());

    let output = run([
        OsString::from("--verify"),
        OsString::from("--state"),
        state.as_os_str().to_owned(),
        OsString::from("--max-bytes"),
        OsString::from("4095"),
    ]);
    let (_, stderr) = text(&output);
    assert_eq!(output.status.code(), Some(2));
    assert!(stderr.contains("state mode requires --max-bytes of at least 4096"));
}
