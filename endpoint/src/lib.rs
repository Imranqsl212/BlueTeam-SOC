use std::{
    collections::BTreeMap,
    env, fs,
    io::{self, Read, Write},
    path::{Path, PathBuf},
    sync::atomic::{AtomicBool, AtomicU64, Ordering},
    thread,
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};

#[cfg(any(target_os = "linux", test))]
mod linux;
mod policy;
mod poll;
mod reliable;
mod sources;
use policy::{Policy, Scope};

const DEFAULT_MAX_BYTES: usize = 1_048_576;
const MIN_SPOOL_BYTES: usize = 128;
const MIN_STATE_SPOOL_BYTES: usize = 4_096;
const MAX_FILE_HASH_BYTES: u64 = 16 << 20;
// These are independent of the on-disk spool limit. They bound the live
// inventory, lifecycle diff and serialized batch before append_bounded sees it.
const MAX_PROCESS_SNAPSHOT: usize = 4_096;
const MAX_PROCESS_EVENTS_PER_POLL: usize = 1_024;
const MIN_INTERVAL_MS: u64 = 500;
const MAX_INTERVAL_MS: u64 = 300_000;
const CONFIG_FILE: &str = "device.conf";
const SEQUENCE_FILE: &str = "sequence";
const SPOOL_FILE: &str = "spool.jsonl";
const COLLECTOR_VERSION: &str = env!("CARGO_PKG_VERSION");
static STAGE_ID: AtomicU64 = AtomicU64::new(0);
static RUNNING: AtomicBool = AtomicBool::new(true);

#[derive(Clone, Debug, Eq, PartialEq)]
struct Config {
    device_id: String,
    alias: String,
}

#[derive(Clone, Debug, Eq, PartialEq)]
struct ProcessInfo {
    pid: u32,
    ppid: u32,
    start_marker: u64,
    name: String,
}

#[derive(Clone, Debug, Eq, PartialEq)]
struct FileState {
    bytes: u64,
    modified_ms: u128,
    digest: String,
}

#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
struct AppendResult {
    bytes: usize,
    records: usize,
    dropped: usize,
}

#[derive(Debug)]
struct CollectionBatch {
    records: Vec<String>,
    processes: BTreeMap<String, ProcessInfo>,
    process_complete: bool,
}

#[derive(Debug)]
struct Options {
    command: Command,
    state: Option<PathBuf>,
    output: Option<PathBuf>,
    alias: Option<String>,
    device_id: Option<String>,
    max_bytes: usize,
    interval_ms: u64,
    policy: Policy,
    reliable: bool,
    agent_pipe: Option<i32>,
}

#[derive(Debug, Eq, PartialEq)]
enum Command {
    Help,
    Init,
    Once,
    Verify,
    Run,
    Status,
}

pub fn main_entry() -> Result<(), String> {
    run(env::args().skip(1).collect())
}

fn run(args: Vec<String>) -> Result<(), String> {
    let options = parse_args(args)?;
    match options.command {
        Command::Help => {
            print_help();
            Ok(())
        }
        Command::Init => initialize(&options),
        Command::Status => status(&options),
        Command::Once => collect_once(&options),
        Command::Verify => verify_connection(&options),
        Command::Run => collect_loop(&options),
    }
}

fn parse_args(args: Vec<String>) -> Result<Options, String> {
    let mut command = None;
    let mut state = None;
    let mut output = None;
    let mut alias = None;
    let mut device_id = None;
    let mut reliable = false;
    let mut agent_pipe = None;
    let mut max_bytes = DEFAULT_MAX_BYTES;
    let mut interval_ms = 5_000;
    let mut policy = policy::Selection::default();
    let mut it = args.into_iter();
    while let Some(arg) = it.next() {
        match arg.as_str() {
            "--help" | "-h" => set_command(&mut command, Command::Help)?,
            "--init" => set_command(&mut command, Command::Init)?,
            "--once" => set_command(&mut command, Command::Once)?,
            "--verify" => set_command(&mut command, Command::Verify)?,
            "--run" => set_command(&mut command, Command::Run)?,
            "--status" => set_command(&mut command, Command::Status)?,
            "--state" => state = Some(PathBuf::from(next_value(&mut it, "--state")?)),
            "--output" => output = Some(PathBuf::from(next_value(&mut it, "--output")?)),
            "--device-alias" => alias = Some(next_value(&mut it, "--device-alias")?),
            "--device-id" => {
                let id = next_value(&mut it, "--device-id")?;
                if id.len() != 32
                    || !id
                        .bytes()
                        .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
                    || device_id.replace(id).is_some()
                {
                    return Err("--device-id requires one server-issued 32-character lowercase hexadecimal identifier".into());
                }
            }
            "--reliable" => reliable = true,
            #[cfg(any(target_os = "linux", target_os = "macos"))]
            "--agent-pipe" if agent_pipe.is_none() => agent_pipe = Some(0),
            "--max-bytes" => {
                max_bytes = next_value(&mut it, "--max-bytes")?
                    .parse()
                    .map_err(|_| "invalid --max-bytes".to_string())?;
            }
            "--interval-ms" => {
                interval_ms = next_value(&mut it, "--interval-ms")?
                    .parse()
                    .map_err(|_| "invalid --interval-ms".to_string())?;
            }
            _ => policy.parse(&arg, &mut it)?,
        }
    }
    let command = command.ok_or("choose --init, --once, --run, --verify, --status or --help")?;
    if !(MIN_SPOOL_BYTES..=64 << 20).contains(&max_bytes) {
        return Err("--max-bytes must be from 128 to 67108864".into());
    }
    if !(MIN_INTERVAL_MS..=MAX_INTERVAL_MS).contains(&interval_ms) {
        return Err("--interval-ms must be from 500 to 300000".into());
    }
    if device_id.is_some() && command != Command::Init {
        return Err("--device-id is only accepted during --init".into());
    }
    if reliable
        && (state.is_none() || !matches!(command, Command::Verify | Command::Once | Command::Run))
    {
        return Err("--reliable requires --verify, --once or --run with --state".into());
    }
    if agent_pipe.is_some() && (command != Command::Run || !reliable) {
        return Err("--agent-pipe requires an agent-managed --run --reliable".into());
    }
    let policy = policy.finish(&command)?;
    Ok(Options {
        command,
        state,
        output,
        alias,
        device_id,
        max_bytes,
        interval_ms,
        policy,
        reliable,
        agent_pipe,
    })
}

fn set_command(slot: &mut Option<Command>, value: Command) -> Result<(), String> {
    if slot.is_some() {
        return Err("choose exactly one command".into());
    }
    *slot = Some(value);
    Ok(())
}

fn next_value(it: &mut impl Iterator<Item = String>, flag: &str) -> Result<String, String> {
    it.next().ok_or_else(|| format!("{flag} requires a value"))
}

fn print_help() {
    println!(
        "Blue SOC endpoint collector (opt-in, local only)\n\n\
Usage:\n  bluesoc-endpoint --init --state DIR --device-alias ALIAS [--device-id ID]\n  \
bluesoc-endpoint --once --state DIR [OPTIONS]\n  \
bluesoc-endpoint --run --state DIR [--interval-ms 5000] [OPTIONS]\n  \
bluesoc-endpoint --verify --state DIR [--reliable]\n  \
bluesoc-endpoint --status --state DIR\n  \
bluesoc-endpoint --once --output FILE [--device-alias ALIAS]\n\n\
Use an ordinary account. Review every selected file and exclude sensitive data.\n\
This program writes a bounded local queue. It does not install a service or transmit rows.\n\
When enrolled, the separate agent delivers queued records to Fleet over mTLS.\n{}",
        policy::HELP
    );
}

fn validate_alias(value: &str) -> bool {
    !value.is_empty()
        && value.len() <= 63
        && value
            .bytes()
            .enumerate()
            .all(|(i, b)| b.is_ascii_alphanumeric() || (i > 0 && matches!(b, b'_' | b'-' | b'.')))
}

fn json(value: &str) -> String {
    let mut out = String::with_capacity(value.len() + 2);
    out.push('"');
    for c in value.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if c.is_control() => out.push_str(&format!("\\u{:04x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

fn canonical_process_name(value: &str) -> Option<String> {
    let value = value.trim();
    if value.is_empty() {
        return None;
    }
    let mut out = String::with_capacity(value.len());
    for character in value.chars() {
        if character.is_control() {
            // U+FFFD is visible and accepted by the schema decoder. This keeps
            // an OS-supplied control byte from invalidating the whole spool.
            out.push('\u{fffd}');
        } else {
            out.push(character);
        }
    }
    Some(out)
}

fn unix_ms() -> Result<u128, String> {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis())
        .map_err(|e| format!("system clock precedes Unix epoch: {e}"))
}

fn hex(data: &[u8]) -> String {
    const DIGITS: &[u8; 16] = b"0123456789abcdef";
    let mut out = String::with_capacity(data.len() * 2);
    for byte in data {
        out.push(DIGITS[(byte >> 4) as usize] as char);
        out.push(DIGITS[(byte & 15) as usize] as char);
    }
    out
}

fn sha256(data: &[u8]) -> [u8; 32] {
    const K: [u32; 64] = [
        0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4,
        0xab1c5ed5, 0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe,
        0x9bdc06a7, 0xc19bf174, 0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f,
        0x4a7484aa, 0x5cb0a9dc, 0x76f988da, 0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7,
        0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967, 0x27b70a85, 0x2e1b2138, 0x4d2c6dfc,
        0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85, 0xa2bfe8a1, 0xa81a664b,
        0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070, 0x19a4c116,
        0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
        0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7,
        0xc67178f2,
    ];
    let mut h = [
        0x6a09e667u32,
        0xbb67ae85,
        0x3c6ef372,
        0xa54ff53a,
        0x510e527f,
        0x9b05688c,
        0x1f83d9ab,
        0x5be0cd19,
    ];
    let bit_len = (data.len() as u64).wrapping_mul(8);
    let mut padded = data.to_vec();
    padded.push(0x80);
    while padded.len() % 64 != 56 {
        padded.push(0);
    }
    padded.extend_from_slice(&bit_len.to_be_bytes());
    for chunk in padded.chunks_exact(64) {
        let mut w = [0u32; 64];
        for (i, word) in chunk.chunks_exact(4).enumerate() {
            w[i] = u32::from_be_bytes([word[0], word[1], word[2], word[3]]);
        }
        for i in 16..64 {
            let s0 = w[i - 15].rotate_right(7) ^ w[i - 15].rotate_right(18) ^ (w[i - 15] >> 3);
            let s1 = w[i - 2].rotate_right(17) ^ w[i - 2].rotate_right(19) ^ (w[i - 2] >> 10);
            w[i] = w[i - 16]
                .wrapping_add(s0)
                .wrapping_add(w[i - 7])
                .wrapping_add(s1);
        }
        let mut a = h[0];
        let mut b = h[1];
        let mut c = h[2];
        let mut d = h[3];
        let mut e = h[4];
        let mut f = h[5];
        let mut g = h[6];
        let mut hh = h[7];
        for i in 0..64 {
            let s1 = e.rotate_right(6) ^ e.rotate_right(11) ^ e.rotate_right(25);
            let ch = (e & f) ^ (!e & g);
            let t1 = hh
                .wrapping_add(s1)
                .wrapping_add(ch)
                .wrapping_add(K[i])
                .wrapping_add(w[i]);
            let s0 = a.rotate_right(2) ^ a.rotate_right(13) ^ a.rotate_right(22);
            let maj = (a & b) ^ (a & c) ^ (b & c);
            let t2 = s0.wrapping_add(maj);
            hh = g;
            g = f;
            f = e;
            e = d.wrapping_add(t1);
            d = c;
            c = b;
            b = a;
            a = t1.wrapping_add(t2);
        }
        for (slot, value) in h.iter_mut().zip([a, b, c, d, e, f, g, hh]) {
            *slot = slot.wrapping_add(value);
        }
    }
    let mut out = [0u8; 32];
    for (dst, value) in out.chunks_exact_mut(4).zip(h) {
        dst.copy_from_slice(&value.to_be_bytes());
    }
    out
}

fn initialize(options: &Options) -> Result<(), String> {
    let state = options
        .state
        .as_ref()
        .ok_or("--init requires --state DIR")?;
    let alias = options
        .alias
        .as_deref()
        .ok_or("--init requires --device-alias")?;
    require_state_spool(options)?;
    if options.output.is_some() || !validate_alias(alias) {
        return Err(
            "--init needs a valid device alias and does not accept output or watch files".into(),
        );
    }
    prepare_state_dir(state)?;
    let _lock = StateLock::acquire(state)?;
    let config_path = state.join(CONFIG_FILE);
    if fs::symlink_metadata(&config_path).is_ok() {
        return Err("device state is already initialized".into());
    }
    let config = Config {
        device_id: match &options.device_id {
            Some(id) => id.clone(),
            None => random_device_id()?,
        },
        alias: alias.to_string(),
    };
    write_private_atomic(&config_path, encode_config(&config).as_bytes())
        .map_err(|e| format!("write device config: {e}"))?;
    write_private_atomic(&state.join(SEQUENCE_FILE), b"0\n")
        .map_err(|e| format!("write sequence: {e}"))?;
    let sequences = reserve_sequences(state, 1)?;
    let row = registration_record(&config, sequences[0], unix_ms()?);
    let appended = append_bounded(&state.join(SPOOL_FILE), &[row], options.max_bytes)
        .map_err(|e| format!("write registration spool: {e}"))?;
    println!(
        "{{\"state\":\"initialized\",\"device_id\":{},\"host_alias\":{},\"spool_records\":{},\"spool_bytes\":{}}}",
        json(&config.device_id), json(&config.alias), appended.records, appended.bytes
    );
    Ok(())
}

fn status(options: &Options) -> Result<(), String> {
    let state = options
        .state
        .as_ref()
        .ok_or("--status requires --state DIR")?;
    if options.output.is_some() || options.alias.is_some() {
        return Err("--status accepts only --state and --max-bytes".into());
    }
    let config = load_config(state)?;
    let spool = read_spool(&state.join(SPOOL_FILE), options.max_bytes)
        .map_err(|e| format!("read spool: {e}"))?;
    let records = spool.iter().filter(|b| **b == b'\n').count();
    let sequence = read_sequence(state)?;
    println!(
        "{{\"state\":\"ready\",\"device_id\":{},\"host_alias\":{},\"os\":{},\"arch\":{},\"collector_version\":{},\"sequence\":{},\"spool_records\":{},\"spool_bytes\":{},\"spool_cap_bytes\":{}}}",
        json(&config.device_id), json(&config.alias), json(env::consts::OS), json(env::consts::ARCH),
        json(COLLECTOR_VERSION), sequence, records, spool.len(), options.max_bytes
    );
    Ok(())
}

// Recovery runs under the exclusive writer lock, before *any* new mutation.
// A marker written after an interrupted poll must not hide its spool boundary.
fn resume_writer(state: &Path, limit: usize) -> Result<(StateLock, Config), String> {
    let lock = StateLock::acquire(state)?;
    let config = load_config(state)?;
    reliable::recover_cursor(state, limit)?;
    Ok((lock, config))
}

fn verify_connection(options: &Options) -> Result<(), String> {
    let state = options
        .state
        .as_ref()
        .ok_or("--verify requires --state DIR")?;
    require_state_spool(options)?;
    if options.alias.is_some() || options.output.is_some() {
        return Err("--verify requires initialized state only".into());
    }
    let (_lock, config) = resume_writer(state, options.max_bytes)?;
    let row = format!(
        r#"{{"schema":1,"kind":"connection_test","observed_unix_ms":{},"device_id":{},"host_alias":{}}}"#,
        unix_ms()?,
        json(&config.device_id),
        json(&config.alias)
    );
    let appended = reliable::append(state, vec![row], options.max_bytes, options.reliable)?;
    print_collection_status("connection_test", &config, &appended);
    Ok(())
}

fn collect_once(options: &Options) -> Result<(), String> {
    if let Some(state) = options.state.as_ref() {
        require_state_spool(options)?;
        if options.output.is_some() || options.alias.is_some() {
            return Err("state collection does not accept --output or --device-alias".into());
        }
        let (_lock, config) = resume_writer(state, options.max_bytes)?;
        let appended = poll::Poller::new().commit(state, &config, options)?;
        print_collection_status("collected", &config, &appended);
        return Ok(());
    }
    legacy_once(options)
}

fn legacy_once(options: &Options) -> Result<(), String> {
    let output = options
        .output
        .as_ref()
        .ok_or("--once requires --state DIR or --output FILE")?;
    if options.policy != Policy::default() {
        return Err(
            "legacy --output supports only minimal. Initialize state to enable other sources"
                .into(),
        );
    }
    let alias = options.alias.as_deref().unwrap_or("unregistered-endpoint");
    if !validate_alias(alias) {
        return Err("invalid --device-alias".into());
    }
    let config = Config {
        device_id: "unregistered".into(),
        alias: alias.into(),
    };
    let records = poll::Poller::new().poll(&config, options)?;
    let at = unix_ms()? as u64;
    let numbered: Vec<String> = records
        .into_iter()
        .enumerate()
        .map(|(i, row)| inject_sequence(row, at.saturating_mul(100_000).saturating_add(i as u64)))
        .collect();
    let appended = append_bounded(output, &numbered, options.max_bytes)
        .map_err(|e| format!("write spool: {e}"))?;
    print_collection_status("collected_unregistered", &config, &appended);
    Ok(())
}

fn collect_loop(options: &Options) -> Result<(), String> {
    let state = options.state.as_ref().ok_or("--run requires --state DIR")?;
    require_state_spool(options)?;
    if options.output.is_some() || options.alias.is_some() {
        return Err("--run with state does not accept --output or --device-alias".into());
    }
    let (_lock, config) = resume_writer(state, options.max_bytes)?;
    RUNNING.store(true, Ordering::SeqCst);
    install_signal_handlers();
    let interval = Duration::from_millis(options.interval_ms);
    let mut poller = poll::Poller::new();
    while keep_running(options.agent_pipe) {
        let appended = match poller.commit(state, &config, options) {
            Err(e) if e == reliable::PAUSED_STOP => {
                eprintln!("{e}. Stored records are retained.");
                break;
            }
            other => other?,
        };
        print_collection_status("running", &config, &appended);
        if !sleep_interruptible(interval, options.agent_pipe) {
            break;
        }
    }
    println!(
        "{{\"state\":\"stopped\",\"device_id\":{}}}",
        json(&config.device_id)
    );
    Ok(())
}

fn require_state_spool(options: &Options) -> Result<(), String> {
    if options.max_bytes < MIN_STATE_SPOOL_BYTES {
        return Err("state mode requires --max-bytes of at least 4096".into());
    }
    Ok(())
}

fn print_collection_status(state: &str, config: &Config, result: &AppendResult) {
    println!(
        "{{\"state\":{},\"device_id\":{},\"spool_records\":{},\"spool_bytes\":{},\"dropped_records\":{}}}",
        json(state), json(&config.device_id), result.records, result.bytes, result.dropped
    );
}

fn create_private_dirs(path: &Path) -> io::Result<()> {
    let mut builder = fs::DirBuilder::new();
    builder.recursive(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::DirBuilderExt;
        // Set the mode at creation, including on missing parent directories.
        // Never chmod an existing path or one substituted during creation.
        builder.mode(0o700);
    }
    builder.create(path)
}

fn prepare_state_dir(path: &Path) -> Result<(), String> {
    create_private_dirs(path).map_err(|e| format!("create state directory: {e}"))?;
    validate_state_dir(path)
}

#[cfg(unix)]
fn owned_and_private(meta: &fs::Metadata) -> bool {
    use std::os::unix::fs::MetadataExt;
    // SAFETY: geteuid has no arguments and returns the process's effective uid.
    let owner = unsafe { geteuid() };
    meta.uid() == owner && meta.mode() & 0o077 == 0
}

#[cfg(unix)]
fn check_private_file(meta: &fs::Metadata) -> io::Result<()> {
    use std::os::unix::fs::MetadataExt;
    // Match the relay's privatefs checks, including for the acknowledgment
    // that authorizes removal of delivered rows from the local queue.
    if !meta.is_file() || !owned_and_private(meta) || meta.nlink() != 1 {
        return Err(io::Error::new(
            io::ErrorKind::PermissionDenied,
            "expected a private regular file owned exclusively by this account",
        ));
    }
    Ok(())
}

fn validate_state_dir(path: &Path) -> Result<(), String> {
    // A trailing slash or '/.' can otherwise cause lstat to follow a final link.
    let path = path.components().as_path();
    let meta = fs::symlink_metadata(path).map_err(|e| format!("inspect state directory: {e}"))?;
    if !meta.file_type().is_dir() {
        return Err("state must be a private directory".into());
    }
    #[cfg(unix)]
    if !owned_and_private(&meta) {
        return Err(
            "state directory must exclude group/other access and belong to this account".into(),
        );
    }
    Ok(())
}

fn random_device_id() -> Result<String, String> {
    #[cfg(unix)]
    {
        let mut file =
            fs::File::open("/dev/urandom").map_err(|e| format!("open OS random source: {e}"))?;
        let mut bytes = [0u8; 16];
        file.read_exact(&mut bytes)
            .map_err(|e| format!("read OS random source: {e}"))?;
        Ok(hex(&bytes))
    }
    #[cfg(not(unix))]
    {
        Err("secure device identity generation is unsupported on this platform".into())
    }
}

fn encode_config(config: &Config) -> String {
    format!(
        "schema=1\ndevice_id={}\nalias={}\n",
        config.device_id, config.alias
    )
}

fn load_config(state: &Path) -> Result<Config, String> {
    validate_state_dir(state)?;
    let data = read_private_file(&state.join(CONFIG_FILE), 4096)
        .map_err(|e| format!("read device config: {e}"))?;
    let text = std::str::from_utf8(&data).map_err(|_| "device config is not UTF-8")?;
    let mut schema = None;
    let mut device_id = None;
    let mut alias = None;
    for line in text.lines() {
        let (key, value) = line.split_once('=').ok_or("invalid device config")?;
        let slot = match key {
            "schema" => &mut schema,
            "device_id" => &mut device_id,
            "alias" => &mut alias,
            _ => return Err("unknown device config field".into()),
        };
        if slot.replace(value).is_some() {
            return Err("duplicate device config field".into());
        }
    }
    let id = device_id.ok_or("missing device_id")?;
    let alias = alias.ok_or("missing alias")?;
    if schema != Some("1")
        || id.len() != 32
        || !id.bytes().all(|b| b.is_ascii_hexdigit())
        || !validate_alias(alias)
    {
        return Err("invalid device config values".into());
    }
    Ok(Config {
        device_id: id.to_ascii_lowercase(),
        alias: alias.into(),
    })
}

fn read_sequence(state: &Path) -> Result<u64, String> {
    let data = read_private_file(&state.join(SEQUENCE_FILE), 64)
        .map_err(|e| format!("read sequence: {e}"))?;
    let text = std::str::from_utf8(&data)
        .map_err(|_| "sequence is not UTF-8")?
        .trim();
    let value: u64 = text.parse().map_err(|_| "invalid sequence value")?;
    if value.to_string() != text {
        return Err("non-canonical sequence value".into());
    }
    Ok(value)
}

fn reserve_sequences(state: &Path, count: usize) -> Result<Vec<u64>, String> {
    if count == 0 {
        return Ok(Vec::new());
    }
    let current = read_sequence(state)?;
    let last = current
        .checked_add(count as u64)
        .ok_or("device sequence exhausted")?;
    write_private_atomic(&state.join(SEQUENCE_FILE), format!("{last}\n").as_bytes())
        .map_err(|e| format!("reserve sequence: {e}"))?;
    Ok((current + 1..=last).collect())
}

fn number_records(state: &Path, records: Vec<String>) -> Result<Vec<String>, String> {
    let sequence = reserve_sequences(state, records.len())?;
    Ok(records
        .into_iter()
        .zip(sequence)
        .map(|(row, seq)| inject_sequence(row, seq))
        .collect())
}

fn inject_sequence(mut row: String, sequence: u64) -> String {
    debug_assert!(row.starts_with('{'));
    row.insert_str(1, &format!("\"sequence\":{sequence},"));
    row
}

fn read_private_file(path: &Path, limit: usize) -> io::Result<Vec<u8>> {
    let meta = fs::symlink_metadata(path)?;
    if !meta.file_type().is_file() || meta.len() > limit as u64 {
        return Err(io::Error::new(
            io::ErrorKind::InvalidData,
            "expected bounded regular file",
        ));
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        check_private_file(&meta)?;
        let file = fs::OpenOptions::new()
            .read(true)
            .custom_flags(o_nofollow())
            .open(path)?;
        let opened = file.metadata()?;
        if !opened.is_file() || opened.len() > limit as u64 {
            return Err(io::Error::new(
                io::ErrorKind::InvalidData,
                "expected bounded regular file",
            ));
        }
        check_private_file(&opened)?;
        let mut data = Vec::new();
        file.take(limit as u64 + 1).read_to_end(&mut data)?;
        if data.len() > limit || data.len() as u64 != opened.len() {
            return Err(io::Error::new(
                io::ErrorKind::InvalidData,
                "file changed or exceeds limit",
            ));
        }
        Ok(data)
    }
    #[cfg(not(unix))]
    {
        fs::read(path)
    }
}

fn write_private_atomic(path: &Path, data: &[u8]) -> io::Result<()> {
    if let Some(parent) = path.parent().filter(|p| !p.as_os_str().is_empty()) {
        create_private_dirs(parent)?;
    }
    #[cfg(unix)]
    match fs::symlink_metadata(path) {
        Ok(meta) => check_private_file(&meta)?,
        Err(e) if e.kind() == io::ErrorKind::NotFound => {}
        Err(e) => return Err(e),
    }
    let stage = stage_path(path);
    let mut created = false;
    let result = (|| {
        let mut file = open_stage(&stage)?;
        created = true;
        file.write_all(data)?;
        file.sync_all()?;
        drop(file);
        fs::rename(&stage, path)?;
        sync_directory(path.parent().unwrap_or_else(|| Path::new(".")))
    })();
    if result.is_err() && created {
        let _ = fs::remove_file(stage);
    }
    result
}

fn stage_path(path: &Path) -> PathBuf {
    let parent = path
        .parent()
        .filter(|p| !p.as_os_str().is_empty())
        .unwrap_or_else(|| Path::new("."));
    let name = path.file_name().unwrap_or_default().to_string_lossy();
    parent.join(format!(
        ".{name}.{}.{}.tmp",
        std::process::id(),
        STAGE_ID.fetch_add(1, Ordering::Relaxed)
    ))
}

fn open_stage(path: &Path) -> io::Result<fs::File> {
    let mut options = fs::OpenOptions::new();
    options.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.mode(0o600).custom_flags(o_nofollow());
    }
    options.open(path)
}

#[cfg(unix)]
fn o_nofollow() -> i32 {
    #[cfg(target_os = "linux")]
    {
        0x20000
    }
    #[cfg(target_os = "macos")]
    {
        0x0100
    }
    #[cfg(not(any(target_os = "linux", target_os = "macos")))]
    {
        0
    }
}

fn sync_directory(path: &Path) -> io::Result<()> {
    let directory = fs::File::open(path)?;
    directory.sync_all()
}

fn append_bounded(path: &Path, lines: &[String], limit: usize) -> io::Result<AppendResult> {
    for line in lines {
        if line.len().saturating_add(1) > limit {
            return Err(io::Error::new(
                io::ErrorKind::InvalidInput,
                "record exceeds spool cap",
            ));
        }
    }
    let mut old = read_spool(path, limit)?;
    for line in lines {
        old.extend_from_slice(line.as_bytes());
        old.push(b'\n');
    }
    let mut dropped = 0;
    if old.len() > limit {
        let excess = old.len() - limit;
        let mut offset = 0;
        for line in old.split_inclusive(|b| *b == b'\n') {
            offset += line.len();
            dropped += 1;
            if offset >= excess {
                break;
            }
        }
        old.drain(..offset);
    }
    write_private_atomic(path, &old)?;
    Ok(AppendResult {
        bytes: old.len(),
        records: old.iter().filter(|b| **b == b'\n').count(),
        dropped,
    })
}

fn read_spool(path: &Path, limit: usize) -> io::Result<Vec<u8>> {
    match fs::symlink_metadata(path) {
        Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(Vec::new()),
        Err(e) => return Err(e),
        Ok(meta) if !meta.file_type().is_file() || meta.len() > limit as u64 => {
            return Err(io::Error::new(
                io::ErrorKind::InvalidData,
                "invalid or oversized spool",
            ));
        }
        Ok(_) => {}
    }
    let data = read_private_file(path, limit)?;
    if !data.is_empty() && *data.last().unwrap_or(&0) != b'\n' {
        return Err(io::Error::new(
            io::ErrorKind::InvalidData,
            "spool ends with partial record",
        ));
    }
    for line in data.split(|b| *b == b'\n').filter(|line| !line.is_empty()) {
        if line.first() != Some(&b'{') || line.last() != Some(&b'}') {
            return Err(io::Error::new(
                io::ErrorKind::InvalidData,
                "spool contains invalid record",
            ));
        }
    }
    Ok(data)
}

struct StateLock {
    file: fs::File,
}

impl StateLock {
    fn acquire(state: &Path) -> Result<Self, String> {
        validate_state_dir(state)?;
        let path = state.join("collector.lock");
        let mut options = fs::OpenOptions::new();
        options.create(true).read(true).write(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            options.mode(0o600).custom_flags(o_nofollow());
        }
        let file = options
            .open(path)
            .map_err(|e| format!("open collector lock: {e}"))?;
        #[cfg(unix)]
        {
            use std::os::fd::AsRawFd;
            let metadata = file
                .metadata()
                .map_err(|e| format!("inspect collector lock: {e}"))?;
            check_private_file(&metadata).map_err(|e| format!("unsafe collector lock: {e}"))?;
            // SAFETY: the descriptor belongs to `file` for the duration of this call.
            let result = unsafe { flock(file.as_raw_fd(), 2 | 4) };
            if result != 0 {
                return Err("another collector owns this state directory".into());
            }
        }
        Ok(Self { file })
    }
}

impl Drop for StateLock {
    fn drop(&mut self) {
        #[cfg(unix)]
        {
            use std::os::fd::AsRawFd;
            // SAFETY: the descriptor remains owned by `self.file` until Drop completes.
            let _ = unsafe { flock(self.file.as_raw_fd(), 8) };
        }
    }
}

#[cfg(unix)]
extern "C" {
    fn geteuid() -> u32;
    fn flock(fd: i32, operation: i32) -> i32;
    fn signal(sig: i32, handler: extern "C" fn(i32)) -> *mut std::ffi::c_void;
}

extern "C" fn stop_handler(_: i32) {
    RUNNING.store(false, Ordering::SeqCst);
}

fn install_signal_handlers() {
    #[cfg(unix)]
    unsafe {
        // SAFETY: `stop_handler` has C signal-handler ABI and only stores to an atomic.
        signal(2, stop_handler);
        signal(15, stop_handler);
    }
}

// A foreground agent owns the only writer of an empty pipe. Check it before
// the first poll and during both kinds of wait, even if the agent died during
// exec. Readable data, hangup, an invalid descriptor or any error means stop.
// Standalone invocations never inspect stdin.
fn keep_running(agent_pipe: Option<i32>) -> bool {
    if !RUNNING.load(Ordering::SeqCst) {
        return false;
    }
    match agent_pipe {
        None => true,
        #[cfg(any(target_os = "linux", target_os = "macos"))]
        Some(fd) => pipe_idle(fd),
        #[cfg(not(any(target_os = "linux", target_os = "macos")))]
        Some(_) => false,
    }
}

#[cfg(any(target_os = "linux", target_os = "macos"))]
fn pipe_idle(fd: i32) -> bool {
    #[repr(C)]
    struct PollFd {
        fd: i32,
        events: i16,
        revents: i16,
    }
    #[cfg(target_os = "linux")]
    type Nfds = std::os::raw::c_ulong;
    #[cfg(target_os = "macos")]
    type Nfds = std::os::raw::c_uint;
    extern "C" {
        fn poll(fds: *mut PollFd, count: Nfds, timeout_ms: i32) -> i32;
    }
    const POLLIN: i16 = 1;
    let mut input = PollFd {
        fd,
        events: POLLIN,
        revents: 0,
    };
    // SAFETY: poll receives one writable pollfd with the target C ABI.
    // A zero timeout never blocks a signal or consumes a byte from the pipe.
    unsafe { poll(&mut input, 1, 0) == 0 }
}

fn sleep_interruptible(duration: Duration, agent_pipe: Option<i32>) -> bool {
    let end = Instant::now() + duration;
    while keep_running(agent_pipe) {
        let remaining = end.saturating_duration_since(Instant::now());
        if remaining.is_zero() {
            return true;
        }
        thread::sleep(remaining.min(Duration::from_millis(100)));
    }
    false
}

fn registration_record(config: &Config, sequence: u64, observed_ms: u128) -> String {
    format!(
        "{{\"sequence\":{sequence},\"schema\":1,\"kind\":\"endpoint_registration\",\"observed_unix_ms\":{observed_ms},\"device_id\":{},\"host_alias\":{},\"os\":{},\"arch\":{},\"collector_version\":{}}}",
        json(&config.device_id), json(&config.alias), json(env::consts::OS), json(env::consts::ARCH),
        json(COLLECTOR_VERSION)
    )
}

#[cfg(test)]
fn collection_records(
    config: &Config,
    processes: &[ProcessInfo],
    process_error: Option<&str>,
    previous_processes: Option<&BTreeMap<String, ProcessInfo>>,
    watch_files: &[PathBuf],
    previous_files: &mut BTreeMap<PathBuf, FileState>,
    started: Instant,
) -> Result<CollectionBatch, String> {
    collection_records_with_sample(
        config,
        poll::Sample {
            processes: processes.to_vec(),
            error: process_error.map(str::to_owned),
            scope: Scope::Tree(7),
            usage: None,
            logical_cpus: 2,
            fields: String::new(),
            records: Vec::new(),
        },
        previous_processes,
        watch_files,
        previous_files,
        started,
    )
}

fn collection_records_with_sample(
    config: &Config,
    sample: poll::Sample,
    previous_processes: Option<&BTreeMap<String, ProcessInfo>>,
    watch_files: &[PathBuf],
    previous_files: &mut BTreeMap<PathBuf, FileState>,
    started: Instant,
) -> Result<CollectionBatch, String> {
    let processes = sample.processes;
    let observed = unix_ms()?;
    let mut effective_process_error = sample.error;
    if effective_process_error.is_none() && processes.len() > MAX_PROCESS_SNAPSHOT {
        effective_process_error = Some(format!(
            "process inventory exceeds the {MAX_PROCESS_SNAPSHOT}-entry safety limit"
        ));
    }
    let process_map: BTreeMap<String, ProcessInfo> = if effective_process_error.is_none() {
        processes
            .iter()
            .cloned()
            .map(|p| (process_key(&p), p))
            .collect()
    } else {
        BTreeMap::new()
    };
    let process_event_count = match previous_processes {
        None => process_map.len(),
        Some(previous) => process_map
            .keys()
            .filter(|key| !previous.contains_key(*key))
            .count()
            .saturating_add(
                previous
                    .keys()
                    .filter(|key| !process_map.contains_key(*key))
                    .count(),
            ),
    };
    let process_snapshot_complete = effective_process_error.is_none();
    let mut emit_process_events = process_snapshot_complete;
    if process_snapshot_complete && process_event_count > MAX_PROCESS_EVENTS_PER_POLL {
        effective_process_error = Some(format!(
            "process lifecycle batch exceeds the {MAX_PROCESS_EVENTS_PER_POLL}-event safety limit; lifecycle events omitted and baseline resynchronized"
        ));
        emit_process_events = false;
    }
    // A bounded, valid snapshot remains safe to adopt even when its lifecycle
    // diff is too large to emit. The health record makes that gap explicit,
    // and adopting the snapshot prevents a permanent retry/error loop.
    let process_complete = process_snapshot_complete;
    let usage = sample.usage;
    let (cpu_user_ms, cpu_system_ms, max_rss_bytes, resource_visibility) = match usage {
        Some((user, system, rss)) => (user, system, rss, "available"),
        None => (0, 0, 0, "unavailable"),
    };
    let logical_cpus = sample.logical_cpus;
    let process_visibility = if effective_process_error.is_some() {
        "error"
    } else if sample.scope == Scope::None {
        "disabled"
    } else {
        process_visibility()
    };
    let process_error = effective_process_error
        .as_deref()
        .map(json)
        .unwrap_or_else(|| "null".into());
    let mut records = vec![format!(
        "{{\"schema\":1,\"kind\":\"endpoint_health\",\"observed_unix_ms\":{observed},\"device_id\":{},\"host_alias\":{},\"os\":{},\"arch\":{},\"collector_version\":{},\"logical_cpus\":{logical_cpus},\"collector_uptime_ms\":{},\"collector_cpu_user_ms\":{},\"collector_cpu_system_ms\":{},\"collector_max_rss_bytes\":{},\"collector_resource_visibility\":{},\"process_visibility\":{},\"process_count\":{},\"process_error\":{}{}}}",
        json(&config.device_id), json(&config.alias), json(env::consts::OS), json(env::consts::ARCH),
        json(COLLECTOR_VERSION), started.elapsed().as_millis(), cpu_user_ms, cpu_system_ms,
        max_rss_bytes, json(resource_visibility), json(process_visibility), process_map.len(), process_error, sample.fields
    )];
    records.extend(sample.records);

    if emit_process_events {
        match previous_processes {
            None => {
                for process in process_map.values() {
                    records.push(process_record(
                        config,
                        observed,
                        "process_observed",
                        process,
                        &process_map,
                    ));
                }
            }
            Some(previous) => {
                for (key, process) in &process_map {
                    if !previous.contains_key(key) {
                        records.push(process_record(
                            config,
                            observed,
                            "process_start",
                            process,
                            &process_map,
                        ));
                    }
                }
                for (key, process) in previous {
                    if !process_map.contains_key(key) {
                        records.push(process_record(
                            config,
                            observed,
                            "process_exit",
                            process,
                            previous,
                        ));
                    }
                }
            }
        }
    }

    for path in watch_files {
        match file_state(path) {
            Ok(current) => {
                let previous = previous_files.insert(path.clone(), current.clone());
                if previous.as_ref() != Some(&current) {
                    let kind = if previous.is_some() {
                        "file_integrity_change"
                    } else {
                        "file_integrity_observation"
                    };
                    records.push(format!(
                        "{{\"schema\":1,\"kind\":{},\"observed_unix_ms\":{observed},\"device_id\":{},\"host_alias\":{},\"path\":{},\"bytes\":{},\"modified_unix_ms\":{},\"sha256\":{}}}",
                        json(kind), json(&config.device_id), json(&config.alias), json(&path.to_string_lossy()),
                        current.bytes, current.modified_ms, json(&current.digest)
                    ));
                }
            }
            Err(error) => {
                previous_files.remove(path);
                records.push(format!(
                    "{{\"schema\":1,\"kind\":\"file_integrity_error\",\"observed_unix_ms\":{observed},\"device_id\":{},\"host_alias\":{},\"path\":{},\"error\":{}}}",
                    json(&config.device_id), json(&config.alias), json(&path.to_string_lossy()), json(&error)
                ));
            }
        }
    }
    Ok(CollectionBatch {
        records,
        processes: process_map,
        process_complete,
    })
}

fn process_key(process: &ProcessInfo) -> String {
    format!("{}:{}", process.pid, process.start_marker)
}

fn process_record(
    config: &Config,
    observed: u128,
    kind: &str,
    process: &ProcessInfo,
    all: &BTreeMap<String, ProcessInfo>,
) -> String {
    let proc_id = format!(
        "{}:{}:{}",
        config.device_id, process.pid, process.start_marker
    );
    let parent = all
        .values()
        .find(|candidate| candidate.pid == process.ppid)
        .map(|p| format!("{}:{}:{}", config.device_id, p.pid, p.start_marker))
        .unwrap_or_default();
    let name = canonical_process_name(&process.name).unwrap_or_else(|| "<unavailable>".into());
    format!(
        "{{\"schema\":1,\"kind\":{},\"observed_unix_ms\":{observed},\"device_id\":{},\"host_alias\":{},\"proc\":{},\"parent\":{},\"pid\":{},\"ppid\":{},\"process_start_marker\":{},\"process_start_clock\":{},\"name\":{}}}",
        json(kind), json(&config.device_id), json(&config.alias), json(&proc_id), json(&parent),
        process.pid, process.ppid, process.start_marker, json(process_start_clock()), json(&name)
    )
}

fn file_state(path: &Path) -> Result<FileState, String> {
    // The record has a separate path field. Keep the diagnostic bounded
    // even when the operator selected a very long file name.
    let mut file = sources::open_regular(path)
        .map_err(|_| "watched file missing, inaccessible or restricted".to_string())?;
    let opened = file.metadata().map_err(|e| e.to_string())?;
    if opened.len() > MAX_FILE_HASH_BYTES {
        return Err("watched target must be a regular file up to 16 MiB".into());
    }
    let mut data = Vec::with_capacity(opened.len() as usize);
    Read::by_ref(&mut file)
        .take(MAX_FILE_HASH_BYTES + 1)
        .read_to_end(&mut data)
        .map_err(|e| format!("read watched file: {e}"))?;
    if data.len() as u64 > MAX_FILE_HASH_BYTES {
        return Err("watched file grew beyond 16 MiB".into());
    }
    let after = file
        .metadata()
        .map_err(|e| format!("inspect watched file after read: {e}"))?;
    if data.len() as u64 != opened.len()
        || after.len() != opened.len()
        || after.modified().ok() != opened.modified().ok()
    {
        return Err("watched file changed while reading".into());
    }
    let modified_ms = after
        .modified()
        .map_err(|e| format!("read watched file time: {e}"))?
        .duration_since(UNIX_EPOCH)
        .map_err(|_| "watched file time precedes Unix epoch")?
        .as_millis();
    Ok(FileState {
        bytes: data.len() as u64,
        modified_ms,
        digest: hex(&sha256(&data)),
    })
}

fn process_visibility() -> &'static str {
    #[cfg(target_os = "macos")]
    {
        "polling_permission_limited"
    }
    #[cfg(target_os = "linux")]
    {
        "polling"
    }
    #[cfg(not(any(target_os = "macos", target_os = "linux")))]
    {
        "unsupported"
    }
}

fn process_start_clock() -> &'static str {
    #[cfg(target_os = "macos")]
    {
        "unix_us"
    }
    #[cfg(target_os = "linux")]
    {
        "boot_ticks"
    }
    #[cfg(not(any(target_os = "macos", target_os = "linux")))]
    {
        "unsupported"
    }
}

#[cfg(any(target_os = "macos", test))]
#[repr(C)]
#[derive(Clone, Copy, Default)]
struct ProcBsdInfo {
    flags: u32,
    status: u32,
    xstatus: u32,
    pid: u32,
    ppid: u32,
    uid: u32,
    gid: u32,
    ruid: u32,
    rgid: u32,
    svuid: u32,
    svgid: u32,
    reserved: u32,
    comm: [i8; 16],
    name: [i8; 32],
    nfiles: u32,
    pgid: u32,
    pjobc: u32,
    tdev: u32,
    tpgid: u32,
    nice: i32,
    start_sec: u64,
    start_usec: u64,
}

#[cfg(any(target_os = "macos", test))]
const _: [(); 136] = [(); std::mem::size_of::<ProcBsdInfo>()];

#[cfg(all(target_os = "macos", not(test)))]
#[link(name = "proc")]
extern "C" {
    fn proc_listallpids(buffer: *mut std::ffi::c_void, buffersize: i32) -> i32;
    fn proc_pidinfo(
        pid: i32,
        flavor: i32,
        arg: u64,
        buffer: *mut std::ffi::c_void,
        buffersize: i32,
    ) -> i32;
}

#[cfg(all(target_os = "macos", not(test)))]
fn process_macos(pid: u32) -> Result<Option<ProcessInfo>, String> {
    const PROC_PIDTBSDINFO: i32 = 3;
    const ESRCH: i32 = 3;
    let requested = i32::try_from(pid)
        .ok()
        .filter(|p| *p > 0)
        .ok_or("invalid PID")?;
    let mut info = ProcBsdInfo::default();
    let size = std::mem::size_of::<ProcBsdInfo>() as i32;
    // SAFETY: the requested PID is positive. The writable buffer has the
    // proc_bsdinfo layout and the exact size required by PROC_PIDTBSDINFO.
    let received = unsafe {
        proc_pidinfo(
            requested,
            PROC_PIDTBSDINFO,
            0,
            (&mut info as *mut ProcBsdInfo).cast(),
            size,
        )
    };
    if received <= 0 && io::Error::last_os_error().raw_os_error() == Some(ESRCH) {
        return Ok(None);
    }
    if received != size {
        return Err("libproc could not read the selected process".into());
    }
    decode_process_macos(pid, &info).map(Some)
}

#[cfg(any(target_os = "macos", test))]
fn decode_process_macos(pid: u32, info: &ProcBsdInfo) -> Result<ProcessInfo, String> {
    if info.pid != pid || info.start_usec >= 1_000_000 {
        return Err("unexpected libproc identity".into());
    }
    let start_marker = info
        .start_sec
        .checked_mul(1_000_000)
        .and_then(|v| v.checked_add(info.start_usec))
        .filter(|v| *v > 0)
        .ok_or("invalid libproc start time")?;
    let raw: &[i8] = if info.name[0] == 0 {
        &info.comm
    } else {
        &info.name
    };
    let bytes: Vec<u8> = raw
        .iter()
        .take_while(|v| **v != 0)
        .map(|v| *v as u8)
        .collect();
    let name = canonical_process_name(&String::from_utf8_lossy(&bytes))
        .ok_or("unavailable process name")?;
    Ok(ProcessInfo {
        pid,
        ppid: info.ppid,
        start_marker,
        name,
    })
}

#[cfg(all(target_os = "macos", not(test)))]
fn collect_processes_macos() -> Result<Vec<ProcessInfo>, String> {
    // SAFETY: a null buffer with zero size is the documented sizing call.
    let count = unsafe { proc_listallpids(std::ptr::null_mut(), 0) };
    if count < 0 {
        return Err("libproc could not enumerate processes".into());
    }
    if count as usize > MAX_PROCESS_SNAPSHOT {
        return Err(format!(
            "process inventory exceeds the {MAX_PROCESS_SNAPSHOT}-entry safety limit"
        ));
    }
    let mut pids = vec![0i32; (count as usize + 64).min(MAX_PROCESS_SNAPSHOT + 1)];
    // SAFETY: the buffer is writable for exactly the byte size passed to libproc.
    let found = unsafe {
        proc_listallpids(
            pids.as_mut_ptr().cast(),
            (pids.len() * std::mem::size_of::<i32>()) as i32,
        )
    };
    let found = complete_macos_process_count(found, pids.len())?;
    pids.truncate(found);
    let mut out = Vec::new();
    for pid in pids.into_iter().filter(|pid| *pid > 0) {
        if let Ok(Some(process)) = process_macos(pid as u32) {
            out.push(process);
        }
    }
    out.sort_by_key(|p| (p.pid, p.start_marker));
    Ok(out)
}

#[cfg(any(target_os = "macos", test))]
fn complete_macos_process_count(found: i32, capacity: usize) -> Result<usize, String> {
    if found < 0 {
        return Err("libproc process enumeration failed".into());
    }
    let found = found as usize;
    if found >= capacity {
        return Err("libproc process inventory may be truncated; retry the next poll".into());
    }
    if found > MAX_PROCESS_SNAPSHOT {
        return Err(format!(
            "process inventory exceeds the {MAX_PROCESS_SNAPSHOT}-entry safety limit"
        ));
    }
    Ok(found)
}

#[cfg(any(target_os = "linux", test))]
fn parse_linux_stat_fields(stat: &[u8]) -> Result<(u32, u64), String> {
    let close = stat
        .iter()
        .rposition(|byte| *byte == b')')
        .ok_or("missing command terminator")?;
    let tail =
        std::str::from_utf8(&stat[close + 1..]).map_err(|_| "non-ASCII stat fields".to_string())?;
    let fields: Vec<&str> = tail.split_whitespace().collect();
    if fields.len() <= 19 {
        return Err("missing required fields".into());
    }
    let ppid = fields[1]
        .parse::<u32>()
        .map_err(|_| "invalid parent pid".to_string())?;
    let start = fields[19]
        .parse::<u64>()
        .map_err(|_| "invalid start marker".to_string())?;
    Ok((ppid, start))
}

#[cfg(any(target_os = "linux", test))]
fn decode_linux_process_name(comm: &[u8]) -> String {
    canonical_process_name(&String::from_utf8_lossy(comm)).unwrap_or_else(|| "<unavailable>".into())
}

#[cfg(target_os = "macos")]
#[repr(C)]
#[derive(Clone, Copy, Default)]
struct TimeVal {
    sec: i64,
    usec: i32,
}

#[cfg(target_os = "linux")]
#[repr(C)]
#[derive(Clone, Copy, Default)]
struct TimeVal {
    sec: i64,
    usec: i64,
}

#[cfg(any(target_os = "macos", target_os = "linux"))]
#[repr(C)]
#[derive(Clone, Copy, Default)]
struct RUsage {
    user: TimeVal,
    system: TimeVal,
    values: [isize; 14],
}

#[cfg(all(
    any(target_os = "macos", target_os = "linux"),
    target_pointer_width = "64"
))]
const _: [(); 144] = [(); std::mem::size_of::<RUsage>()];

#[cfg(any(target_os = "macos", target_os = "linux"))]
extern "C" {
    fn getrusage(who: i32, usage: *mut RUsage) -> i32;
}

fn resource_usage() -> Option<(u128, u128, u64)> {
    #[cfg(any(target_os = "macos", target_os = "linux"))]
    {
        let mut usage = RUsage::default();
        // SAFETY: `usage` has the target Unix rusage layout and is writable for the call.
        if unsafe { getrusage(0, &mut usage) } == 0 {
            let user = timeval_ms(usage.user);
            let system = timeval_ms(usage.system);
            let raw = usage.values[0].max(0) as u64;
            #[cfg(target_os = "linux")]
            let rss = raw.saturating_mul(1024);
            #[cfg(not(target_os = "linux"))]
            let rss = raw;
            return Some((user, system, rss));
        }
    }
    None
}

#[cfg(any(target_os = "macos", target_os = "linux"))]
fn timeval_ms(value: TimeVal) -> u128 {
    let sec = value.sec.max(0) as u128;
    let usec = value.usec.max(0) as u128;
    sec.saturating_mul(1000).saturating_add(usec / 1000)
}

#[cfg(test)]
mod tests {
    use super::*;

    pub(super) struct TestDir(PathBuf);

    impl TestDir {
        pub(super) fn path(&self) -> &Path {
            &self.0
        }

        pub(super) fn new(label: &str) -> Self {
            let path = env::temp_dir().join(format!(
                "bluesoc-endpoint-{label}-{}-{}",
                std::process::id(),
                STAGE_ID.fetch_add(1, Ordering::Relaxed)
            ));
            assert!(!path.exists(), "test fixture path must be unused");
            Self(path)
        }
    }

    impl Drop for TestDir {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    fn options(command: Command, state: PathBuf) -> Options {
        Options {
            command,
            state: Some(state),
            output: None,
            alias: None,
            device_id: None,
            max_bytes: DEFAULT_MAX_BYTES,
            interval_ms: 500,
            policy: Policy::default(),
            reliable: false,
            agent_pipe: None,
        }
    }

    #[test]
    #[cfg(unix)]
    fn source_links_cannot_select_credential_files() {
        use std::os::unix::fs::symlink;
        let root = TestDir::new("input");
        let hidden = root.path().join(".ssh");
        fs::create_dir_all(&hidden).unwrap();
        let sensitive = hidden.join("config");
        fs::write(&sensitive, b"synthetic").unwrap();
        let link = root.path().join("link");
        symlink(&hidden, &link).unwrap();
        assert!(file_state(&link.join("config")).is_err());
        let alias = root.path().join("alias");
        fs::hard_link(&sensitive, &alias).unwrap();
        assert!(file_state(&alias).is_err());
        assert!(sources::open_regular(&alias).is_err());
        let selected = root.path().join("selected.log");
        fs::write(&selected, b"fixture").unwrap();
        assert!(file_state(&selected).is_ok());
    }

    #[test]
    fn sha256_and_json_are_stable() {
        assert_eq!(
            hex(&sha256(b"abc")),
            "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
        );
        assert_eq!(json("a\n\"b"), "\"a\\n\\\"b\"");
    }

    #[test]
    fn argument_contract_requires_one_explicit_command() {
        assert!(parse_args(vec![]).is_err());
        assert!(parse_args(vec!["--once".into(), "--run".into()]).is_err());
        assert!(parse_args(vec!["--run".into(), "--interval-ms".into(), "499".into()]).is_err());
        assert!(parse_args(vec![
            "--once".into(),
            "--output".into(),
            "spool".into(),
            "--max-bytes".into(),
            "127".into()
        ])
        .is_err());
        assert!(parse_args(vec![
            "--once".into(),
            "--output".into(),
            "spool".into(),
            "--max-bytes".into(),
            "128".into()
        ])
        .is_ok());
        let parsed = parse_args(vec![
            "--once".into(),
            "--state".into(),
            "private".into(),
            "--watch-file".into(),
            "notice.txt".into(),
        ])
        .unwrap();
        assert_eq!(parsed.command, Command::Once);
        assert_eq!(parsed.policy.watch_files, vec![PathBuf::from("notice.txt")]);
    }

    #[cfg(any(target_os = "linux", target_os = "macos"))]
    #[test]
    fn agent_pipe_requires_a_reliable_foreground_invocation() {
        let parse = |s: &str| parse_args(s.split_whitespace().map(String::from).collect());
        let foreground = "--run --state fixture --reliable";
        assert_eq!(parse(foreground).unwrap().agent_pipe, None);
        let managed = format!("{foreground} --agent-pipe");
        assert_eq!(parse(&managed).unwrap().agent_pipe, Some(0));
        assert!(parse(&format!("{managed} --agent-pipe")).is_err());
        assert!(parse("--run --state fixture --agent-pipe").is_err());
        assert!(parse("--once --state fixture --reliable --agent-pipe").is_err());
        assert!(parse("--verify --state fixture --reliable --agent-pipe").is_err());
    }

    #[cfg(any(target_os = "linux", target_os = "macos"))]
    fn synthetic_pipe() -> (fs::File, fs::File) {
        use std::os::fd::FromRawFd;
        extern "C" {
            fn pipe(fds: *mut i32) -> i32;
        }
        let mut fds = [-1; 2];
        // SAFETY: pipe initializes both slots on success. Each descriptor
        // is transferred to exactly one File and closed when it is dropped.
        unsafe {
            assert_eq!(pipe(fds.as_mut_ptr()), 0);
            (fs::File::from_raw_fd(fds[0]), fs::File::from_raw_fd(fds[1]))
        }
    }

    #[cfg(any(target_os = "linux", target_os = "macos"))]
    #[test]
    fn agent_pipe_rejects_data_without_reading_it() {
        use std::os::fd::AsRawFd;
        let (mut input, mut owner) = synthetic_pipe();
        let fd = Some(input.as_raw_fd());
        assert!(keep_running(fd));
        owner.write_all(b"x").unwrap();
        assert!(!keep_running(fd));
        drop(owner);
        let mut byte = [0];
        input.read_exact(&mut byte).unwrap();
        assert_eq!(&byte, b"x");
    }

    #[cfg(any(target_os = "linux", target_os = "macos"))]
    #[test]
    fn agent_pipe_eof_stops_before_a_sample_and_during_queue_pressure() {
        use std::os::fd::AsRawFd;
        let (input, owner) = synthetic_pipe();
        let fd = Some(input.as_raw_fd());
        assert!(sleep_interruptible(Duration::ZERO, fd));
        drop(owner);
        assert!(!keep_running(fd));
        assert!(keep_running(None));

        let dir = TestDir::new("owner-gone");
        let state = dir.path();
        prepare_state_dir(state).unwrap();
        let pending = b"{\"sequence\":1,\"kind\":\"pending\"}\n";
        write_private_atomic(&state.join(SEQUENCE_FILE), b"1\n").unwrap();
        write_private_atomic(&state.join(SPOOL_FILE), pending).unwrap();
        let mut pause = || {
            let active = sleep_interruptible(Duration::ZERO, fd);
            assert!(!active);
            active
        };
        let result = reliable::append_with_cursor(
            state,
            vec![r#"{"kind":"next"}"#.to_string()],
            pending.len(),
            true,
            None,
            Some(&mut pause),
        );
        assert_eq!(result.unwrap_err(), reliable::PAUSED_STOP);
        assert_eq!(read_sequence(state).unwrap(), 1);
        assert_eq!(fs::read(state.join(SPOOL_FILE)).unwrap(), pending);
    }

    #[test]
    fn initialize_creates_private_identity_and_registration() {
        let root = TestDir::new("init");
        let mut opts = options(Command::Init, root.0.clone());
        opts.alias = Some("lab-mac-01".into());
        initialize(&opts).unwrap();
        let config = load_config(&root.0).unwrap();
        assert_eq!(config.alias, "lab-mac-01");
        assert_eq!(config.device_id.len(), 32);
        assert_eq!(read_sequence(&root.0).unwrap(), 1);
        let spool =
            String::from_utf8(read_spool(&root.0.join(SPOOL_FILE), DEFAULT_MAX_BYTES).unwrap())
                .unwrap();
        assert!(spool.contains("\"kind\":\"endpoint_registration\""));
        assert!(spool.contains(&config.device_id));
        assert!(initialize(&opts).is_err());
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            assert_eq!(
                fs::metadata(&root.0).unwrap().permissions().mode() & 0o777,
                0o700
            );
            assert_eq!(
                fs::metadata(root.0.join(CONFIG_FILE))
                    .unwrap()
                    .permissions()
                    .mode()
                    & 0o777,
                0o600
            );
        }
    }

    #[test]
    fn undersized_registered_spool_is_rejected_before_state_creation() {
        let root = TestDir::new("small-state");
        let mut opts = options(Command::Init, root.0.clone());
        opts.alias = Some("lab-mac-02".into());
        opts.max_bytes = MIN_SPOOL_BYTES;
        assert!(initialize(&opts).is_err());
        assert!(!root.0.exists());
    }

    #[test]
    fn sequence_reservation_never_reuses_ids() {
        let root = TestDir::new("sequence");
        prepare_state_dir(&root.0).unwrap();
        write_private_atomic(&root.0.join(SEQUENCE_FILE), b"41\n").unwrap();
        assert_eq!(reserve_sequences(&root.0, 3).unwrap(), vec![42, 43, 44]);
        assert_eq!(reserve_sequences(&root.0, 1).unwrap(), vec![45]);
    }

    #[test]
    fn bounded_spool_drops_only_complete_old_records() {
        let root = TestDir::new("spool");
        prepare_state_dir(&root.0).unwrap();
        let path = root.0.join(SPOOL_FILE);
        let lines = vec![
            format!("{{\"n\":1,\"v\":{}}}", json(&"a".repeat(80))),
            format!("{{\"n\":2,\"v\":{}}}", json(&"b".repeat(80))),
            format!("{{\"n\":3,\"v\":{}}}", json(&"c".repeat(80))),
        ];
        let result = append_bounded(&path, &lines, 200).unwrap();
        let data = String::from_utf8(read_spool(&path, 200).unwrap()).unwrap();
        assert!(result.dropped > 0);
        assert!(data.contains("\"n\":3"));
        assert!(!data.contains("\"n\":1"));
        assert!(data.ends_with('\n'));
    }

    #[test]
    fn file_integrity_is_opt_in_and_detects_change() {
        let root = TestDir::new("fim");
        prepare_state_dir(&root.0).unwrap();
        let watched = root.0.join("watched.txt");
        fs::write(&watched, b"first").unwrap();
        let config = Config {
            device_id: "1".repeat(32),
            alias: "station-1".into(),
        };
        let mut previous_files = BTreeMap::new();
        let first = collection_records(
            &config,
            &[],
            None,
            None,
            std::slice::from_ref(&watched),
            &mut previous_files,
            Instant::now(),
        )
        .unwrap();
        assert!(first
            .records
            .iter()
            .any(|row| row.contains("file_integrity_observation")));
        let unchanged = collection_records(
            &config,
            &[],
            None,
            Some(&BTreeMap::new()),
            std::slice::from_ref(&watched),
            &mut previous_files,
            Instant::now(),
        )
        .unwrap();
        assert!(!unchanged
            .records
            .iter()
            .any(|row| row.contains("file_integrity_")));
        fs::write(&watched, b"second").unwrap();
        let changed = collection_records(
            &config,
            &[],
            None,
            Some(&BTreeMap::new()),
            std::slice::from_ref(&watched),
            &mut previous_files,
            Instant::now(),
        )
        .unwrap();
        assert!(changed
            .records
            .iter()
            .any(|row| row.contains("file_integrity_change")));
    }

    #[test]
    fn unavailable_watch_target_is_a_health_record_not_a_poll_failure() {
        let root = TestDir::new("fim-error");
        let missing = root.0.join("missing.txt");
        let config = Config {
            device_id: "3".repeat(32),
            alias: "station-3".into(),
        };
        let mut previous_files = BTreeMap::new();
        let batch = collection_records(
            &config,
            &[],
            None,
            None,
            std::slice::from_ref(&missing),
            &mut previous_files,
            Instant::now(),
        )
        .unwrap();
        assert!(batch
            .records
            .iter()
            .any(|row| row.contains("\"kind\":\"file_integrity_error\"")));
        assert!(previous_files.is_empty());
    }

    #[test]
    fn process_names_replace_controls_before_serialization() {
        assert_eq!(
            canonical_process_name("worker\u{1f}name\n"),
            Some("worker\u{fffd}name".into())
        );
        assert_eq!(canonical_process_name(" \n\t "), None);

        let config = Config {
            device_id: "5".repeat(32),
            alias: "station-5".into(),
        };
        let process = ProcessInfo {
            pid: 8,
            ppid: 1,
            start_marker: 11,
            name: "unsafe\u{1}name".into(),
        };
        let map = BTreeMap::from([(process_key(&process), process.clone())]);
        let row = process_record(
            &config,
            1_773_133_240_123,
            "process_observed",
            &process,
            &map,
        );
        assert!(row.contains("unsafe�name"));
        assert!(!row.contains("\\u0001"));
        assert!(!row.chars().any(|character| character.is_control()));
    }

    #[test]
    fn linux_process_metadata_is_bounded_and_lossy_names_remain_visible() {
        let mut fields = vec!["S", "42"];
        fields.extend(std::iter::repeat("0").take(17));
        fields.push("1234");
        let mut stat = b"9 (command with ) byte) ".to_vec();
        stat.extend_from_slice(fields.join(" ").as_bytes());
        assert_eq!(parse_linux_stat_fields(&stat).unwrap(), (42, 1234));
        assert!(parse_linux_stat_fields(b"9 (command) S \xff").is_err());
        assert_eq!(decode_linux_process_name(b"worker\xff\n"), "worker\u{fffd}");
        assert_eq!(decode_linux_process_name(b"\n\t"), "<unavailable>");
    }

    #[test]
    fn macos_single_process_decodes_only_synthetic_bsd_records() {
        let mut info = ProcBsdInfo {
            pid: 42,
            ppid: 15,
            start_sec: 33,
            start_usec: 400,
            ..Default::default()
        };
        info.comm[..3].copy_from_slice(&[102, 111, 111]);
        assert_eq!(decode_process_macos(42, &info).unwrap().name, "foo");
        info.name[..3].copy_from_slice(&[98, 97, 114]);
        let mut target = poll::SingleProcess::default();
        let rows = target
            .read(42, |pid| decode_process_macos(pid, &info).map(Some))
            .unwrap();
        assert_eq!(
            rows[0],
            ProcessInfo {
                pid: 42,
                ppid: 0,
                start_marker: 33_000_400,
                name: "bar".into()
            }
        );
        assert!(decode_process_macos(45, &info).is_err());
        info.start_usec = 1_000_000;
        assert!(decode_process_macos(42, &info).is_err());
    }

    #[test]
    fn a_full_macos_process_buffer_is_never_treated_as_complete() {
        assert_eq!(complete_macos_process_count(4, 5).unwrap(), 4);
        assert!(complete_macos_process_count(5, 5)
            .unwrap_err()
            .contains("may be truncated"));
    }

    #[test]
    fn oversized_process_inventory_becomes_bounded_health_error() {
        let config = Config {
            device_id: "6".repeat(32),
            alias: "station-6".into(),
        };
        let processes: Vec<ProcessInfo> = (0..=MAX_PROCESS_SNAPSHOT)
            .map(|index| ProcessInfo {
                pid: index as u32 + 1,
                ppid: 1,
                start_marker: index as u64 + 1,
                name: "bounded".into(),
            })
            .collect();
        let mut files = BTreeMap::new();
        let batch = collection_records(
            &config,
            &processes,
            None,
            None,
            &[],
            &mut files,
            Instant::now(),
        )
        .unwrap();
        assert!(!batch.process_complete);
        assert!(batch.processes.is_empty());
        assert_eq!(batch.records.len(), 1);
        assert!(batch.records[0].contains("\"process_visibility\":\"error\""));
        assert!(batch.records[0].contains("process inventory exceeds"));
    }

    #[test]
    fn oversized_lifecycle_diff_is_not_materialized_and_resynchronizes() {
        let config = Config {
            device_id: "7".repeat(32),
            alias: "station-7".into(),
        };
        let processes: Vec<ProcessInfo> = (0..=MAX_PROCESS_EVENTS_PER_POLL)
            .map(|index| ProcessInfo {
                pid: index as u32 + 1,
                ppid: 1,
                start_marker: index as u64 + 1,
                name: "bounded".into(),
            })
            .collect();
        let previous = BTreeMap::new();
        let mut files = BTreeMap::new();
        let batch = collection_records(
            &config,
            &processes,
            None,
            Some(&previous),
            &[],
            &mut files,
            Instant::now(),
        )
        .unwrap();
        assert!(batch.process_complete);
        assert_eq!(batch.processes.len(), MAX_PROCESS_EVENTS_PER_POLL + 1);
        assert_eq!(batch.records.len(), 1);
        assert!(batch.records[0].contains("lifecycle batch exceeds"));
        assert!(batch.records[0].contains("baseline resynchronized"));
        assert!(!batch.records[0].contains("\"kind\":\"process_start\""));

        let recovered = collection_records(
            &config,
            &processes,
            None,
            Some(&batch.processes),
            &[],
            &mut files,
            Instant::now(),
        )
        .unwrap();
        assert!(recovered.process_complete);
        assert_eq!(recovered.records.len(), 1);
        assert!(recovered.records[0].contains("\"process_visibility\":"));
        assert!(!recovered.records[0].contains("lifecycle batch exceeds"));
    }

    #[test]
    fn lifecycle_diff_uses_scoped_process_identity() {
        let config = Config {
            device_id: "2".repeat(32),
            alias: "station-2".into(),
        };
        let old = ProcessInfo {
            pid: 7,
            ppid: 1,
            start_marker: 10,
            name: "old".into(),
        };
        let new = ProcessInfo {
            pid: 7,
            ppid: 1,
            start_marker: 20,
            name: "new".into(),
        };
        let previous = BTreeMap::from([(process_key(&old), old)]);
        let mut files = BTreeMap::new();
        let batch = collection_records(
            &config,
            &[new],
            None,
            Some(&previous),
            &[],
            &mut files,
            Instant::now(),
        )
        .unwrap();
        assert_eq!(
            batch
                .records
                .iter()
                .filter(|row| row.contains("\"kind\":\"process_start\""))
                .count(),
            1
        );
        assert_eq!(
            batch
                .records
                .iter()
                .filter(|row| row.contains("\"kind\":\"process_exit\""))
                .count(),
            1
        );
    }

    #[test]
    fn process_poll_error_is_reported_without_false_exits() {
        let config = Config {
            device_id: "4".repeat(32),
            alias: "station-4".into(),
        };
        let known = ProcessInfo {
            pid: 7,
            ppid: 1,
            start_marker: 10,
            name: "known".into(),
        };
        let previous = BTreeMap::from([(process_key(&known), known)]);
        let mut files = BTreeMap::new();
        let batch = collection_records(
            &config,
            &[],
            Some("process source temporarily unavailable"),
            Some(&previous),
            &[],
            &mut files,
            Instant::now(),
        )
        .unwrap();
        assert!(batch.records[0].contains("\"process_visibility\":\"error\""));
        assert!(batch.records[0].contains("process source temporarily unavailable"));
        assert!(!batch.records.iter().any(|row| row.contains("process_exit")));
        assert!(batch.processes.is_empty());
        assert!(!batch.process_complete);
    }

    #[test]
    fn process_inventory_is_disabled_without_explicit_scope() {
        let options = parse_args(vec!["--run".into(), "--state".into(), "fixture".into()]).unwrap();
        assert_eq!(options.policy.scope, Scope::None);
        assert!(matches!(options.policy.profile, policy::Profile::Minimal));
        assert!(!options.policy.metrics);
    }

    #[test]
    fn one_shot_defaults_to_private_health_and_preserves_the_assigned_identity() {
        let root = TestDir::new("minimal");
        let state = root.0.to_str().unwrap().to_string();
        let id = "d".repeat(32);
        for invalid in ["short", &"D".repeat(32), &"x".repeat(32)] {
            assert!(
                parse_args(vec!["--init".into(), "--device-id".into(), invalid.into()]).is_err()
            );
        }
        run(vec![
            "--init".into(),
            "--state".into(),
            state.clone(),
            "--device-alias".into(),
            "unit-host".into(),
            "--device-id".into(),
            id.clone(),
        ])
        .unwrap();
        assert_eq!(load_config(&root.0).unwrap().device_id, id);
        run(vec![
            "--once".into(),
            "--state".into(),
            state.clone(),
            "--reliable".into(),
        ])
        .unwrap();
        let spool = fs::read_to_string(root.0.join(SPOOL_FILE)).unwrap();
        assert_eq!(spool.lines().count(), 2);
        let health = spool.lines().nth(1).unwrap();
        assert!(health.contains(r#""collection_profile":"minimal""#));
        assert!(health.contains(r#""process_visibility":"disabled""#));
        assert!(health.contains(r#""metrics_visibility":"disabled""#));
        assert!(health.contains(r#""process_count":0,"#));
        assert!(!health.contains(r#""name":"#));
        assert!(run(vec![
            "--once".into(),
            "--state".into(),
            state,
            "--max-bytes".into(),
            "4095".into()
        ])
        .is_err());
        assert_eq!(read_sequence(&root.0).unwrap(), 2);
    }

    #[test]
    fn a_full_queue_does_not_advance_the_ssh_log_across_restart() {
        let root = TestDir::new("log-resume");
        let mut init = options(Command::Init, root.0.clone());
        init.alias = Some("log-unit".into());
        initialize(&init).unwrap();
        let log = root.0.join("fixture");
        fs::write(
            &log,
            "sshd[42]: Failed password for unit from 192.0.2.44 port 3020 ssh2\n".repeat(20),
        )
        .unwrap();
        let mut collect = options(Command::Once, root.0.clone());
        collect.policy.profile = policy::Profile::Custom;
        collect.policy.system_log = Some(log.clone());
        collect.max_bytes = MIN_STATE_SPOOL_BYTES;
        collect.reliable = true;
        assert!(collect_once(&collect).unwrap_err().contains("full"));
        assert!(!root.0.join("log.cursor").exists());
        collect.max_bytes = DEFAULT_MAX_BYTES;
        collect_once(&collect).unwrap();
        collect_once(&collect).unwrap();
        let raw = fs::read_to_string(root.0.join(SPOOL_FILE)).unwrap();
        assert_eq!(raw.matches(r#""kind":"login""#).count(), 20);
        assert!(!raw.contains("password"));
        fs::write(&log, "deleted prefix\n").unwrap();
        collect_once(&collect).unwrap();
        let raw = fs::read_to_string(root.0.join(SPOOL_FILE)).unwrap();
        assert!(raw
            .lines()
            .last()
            .unwrap()
            .contains(r#""security_event_visibility":"error""#));
    }

    #[cfg(unix)]
    #[test]
    fn private_state_linked_ack_cannot_discard_a_pending_record() {
        let root = TestDir::new("private-ack");
        let state = root.path();
        prepare_state_dir(state).unwrap();
        let spool = state.join(SPOOL_FILE);
        let pending = b"{\"sequence\":1,\"kind\":\"pending\"}\n";
        write_private_atomic(&spool, pending).unwrap();
        write_private_atomic(&state.join(SEQUENCE_FILE), b"1\n").unwrap();
        // Another queue's receipt is not proof of delivery, even though its
        // contents, owner and mode are indistinguishable from a real ack.
        let ack = state.join("ack");
        let other = state.join("other-ack");
        write_private_atomic(&other, b"1\n").unwrap();
        fs::hard_link(&other, &ack).unwrap();
        let next = vec![r#"{"kind":"next"}"#.to_string()];
        let result = reliable::append(state, next.clone(), 4096, true);
        assert_eq!(
            fs::read(&spool).unwrap(),
            pending,
            "the linked receipt displaced the pending record"
        );
        assert!(result.is_err());
        assert_eq!(fs::read(&ack).unwrap(), b"1\n");
        fs::remove_file(ack).unwrap();
        assert_eq!(read_sequence(state).unwrap(), 1);
        let result = reliable::append(state, next, 4096, true).unwrap();
        assert_eq!(result.records, 2);
        assert!(read_spool(&spool, 4096).unwrap().starts_with(pending));
    }

    #[cfg(unix)]
    #[test]
    fn private_state_rejects_linked_lock_and_spool() {
        let root = TestDir::new("private-lock");
        let state = root.path();
        prepare_state_dir(state).unwrap();
        let spool = state.join(SPOOL_FILE);
        write_private_atomic(&spool, b"{}\n").unwrap();
        let lock = state.join("collector.lock");
        fs::hard_link(&spool, &lock).unwrap();
        assert!(StateLock::acquire(state).is_err());
        assert!(read_spool(&spool, 4096).is_err());
        fs::remove_file(&lock).unwrap();
        let first = StateLock::acquire(state).unwrap();
        assert!(StateLock::acquire(state).is_err());
        drop(first);
        assert!(StateLock::acquire(state).is_ok());
        assert_eq!(read_spool(&spool, 4096).unwrap(), b"{}\n");
    }

    #[cfg(unix)]
    #[test]
    fn private_state_writes_preserve_unsafe_destinations() {
        use std::os::unix::fs::{symlink, PermissionsExt};
        let root = TestDir::new("private-replace");
        let state = root.path();
        prepare_state_dir(state).unwrap();
        let original = state.join("fixture");
        let target = state.join("log.cursor");
        write_private_atomic(&original, b"unchanged").unwrap();
        fs::hard_link(&original, &target).unwrap();
        assert!(write_private_atomic(&target, b"changed").is_err());
        assert_eq!(fs::read(&target).unwrap(), b"unchanged");
        fs::remove_file(&target).unwrap();
        symlink(&original, &target).unwrap();
        assert!(write_private_atomic(&target, b"changed").is_err());
        assert_eq!(fs::read_link(&target).unwrap(), original);
        fs::set_permissions(&original, fs::Permissions::from_mode(0o640)).unwrap();
        assert!(write_private_atomic(&original, b"changed").is_err());
        assert_eq!(fs::read(&original).unwrap(), b"unchanged");
    }

    #[cfg(unix)]
    #[test]
    fn private_state_creation_excludes_group_access_and_directory_aliases() {
        use std::os::unix::fs::{symlink, PermissionsExt};
        let root = TestDir::new("private-path");
        let state = root.path().join("state");
        prepare_state_dir(&state).unwrap();
        for path in [root.path(), &state] {
            assert_eq!(fs::metadata(path).unwrap().permissions().mode() & 0o077, 0);
        }
        let alias = root.path().join("alias");
        symlink(&state, &alias).unwrap();
        for path in [alias.clone(), alias.join(""), alias.join(".")] {
            assert!(prepare_state_dir(&path).is_err());
            assert!(StateLock::acquire(&path).is_err());
        }
        fs::set_permissions(&state, fs::Permissions::from_mode(0o750)).unwrap();
        assert!(prepare_state_dir(&state).is_err());
        assert_eq!(
            fs::metadata(&state).unwrap().permissions().mode() & 0o777,
            0o750
        );
        assert!(!state.join("collector.lock").exists());
    }

    #[cfg(unix)]
    #[test]
    fn collector_lock_rejects_group_readable_state() {
        use std::os::unix::fs::PermissionsExt;
        let root = TestDir::new("lock-mode");
        prepare_state_dir(&root.0).unwrap();
        let lock = root.0.join("collector.lock");
        fs::write(&lock, b"").unwrap();
        fs::set_permissions(&lock, fs::Permissions::from_mode(0o640)).unwrap();
        assert!(StateLock::acquire(&root.0).is_err());
    }
}
