// The relay owns the atomic, private ack watermark. Only the collector owns
// the spool. A stale watermark may cause retries, never loss of a pending row.
use super::{
    inject_sequence, number_records, read_private_file, read_sequence, read_spool,
    reserve_sequences, write_private_atomic, AppendResult, SPOOL_FILE,
};
use std::{fs, io, path::Path};

// The spool and source checkpoint are separate atomic files. Save just the
// new cursor and a fingerprint of each possible final row before publishing
// the spool. Rows include a unique sequence. The exclusive writer runs
// recovery before any other append or pruning, including a verification.
fn boundary(data: &[u8]) -> [u8; 32] {
    let row = data
        .strip_suffix(b"\n")
        .unwrap_or(data)
        .rsplit(|b| *b == b'\n')
        .next()
        .unwrap_or_default();
    crate::sha256(row)
}

fn stage_cursor(
    state: &Path,
    before: [u8; 32],
    after: [u8; 32],
    cursor: &[u8],
) -> Result<(), String> {
    let mut bytes = Vec::from(before);
    bytes.extend_from_slice(&after);
    bytes.extend_from_slice(cursor);
    bytes.extend_from_slice(&crate::sha256(&bytes));
    write_private_atomic(&state.join("log.pending"), &bytes)
        .map_err(|e| format!("prepare log cursor: {e}"))
}

fn save_cursor(state: &Path, cursor: &[u8]) -> Result<(), String> {
    write_private_atomic(&state.join("log.cursor"), cursor)
        .map_err(|e| format!("commit log cursor: {e}"))
}

fn clear_pending(state: &Path) -> Result<(), String> {
    fs::remove_file(state.join("log.pending"))
        .and_then(|()| crate::sync_directory(state))
        .map_err(|e| format!("finish log cursor: {e}"))
}

pub fn recover_cursor(state: &Path, limit: usize) -> Result<(), String> {
    let bytes = match read_private_file(&state.join("log.pending"), 256) {
        Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(()),
        Err(e) => return Err(format!("read pending log cursor: {e}")),
        Ok(bytes) => bytes,
    };
    if bytes.len() < 96 {
        return Err("incomplete pending log cursor".into());
    }
    let (pending, check) = bytes.split_at(bytes.len() - 32);
    if crate::sha256(pending) != check {
        return Err("invalid pending log cursor checksum".into());
    }
    let cursor = &pending[64..];
    crate::sources::Cursor::decode(cursor)?;
    let spool =
        read_spool(&state.join(SPOOL_FILE), limit).map_err(|e| format!("read spool: {e}"))?;
    let current = boundary(&spool);
    if current == pending[32..64] {
        save_cursor(state, cursor)?;
    } else if current != pending[..32] {
        return Err("pending log cursor does not match the spool, inspect private state".into());
    }
    clear_pending(state)
}

fn watermark(state: &Path, last: u64) -> Result<u64, String> {
    let bytes = match read_private_file(&state.join("ack"), 32) {
        Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(0),
        Err(e) => return Err(format!("read acknowledgment: {e}")),
        Ok(bytes) => bytes,
    };
    let ack = std::str::from_utf8(&bytes)
        .ok()
        .and_then(|s| s.strip_suffix('\n'))
        .and_then(|s| s.parse::<u64>().ok().filter(|value| value.to_string() == s))
        .ok_or("invalid acknowledgment watermark")?;
    if ack > last {
        return Err("acknowledgment exceeds reserved sequence".into());
    }
    Ok(ack)
}

pub fn append(
    state: &Path,
    rows: Vec<String>,
    limit: usize,
    reliable: bool,
) -> Result<AppendResult, String> {
    append_with_cursor(state, rows, limit, reliable, None, None)
}

fn sequence_of(line: &[u8], previous: u64, last: u64) -> Result<u64, String> {
    line.strip_prefix(b"{\"sequence\":")
        .and_then(|rest| rest.split(|b| *b == b',').next())
        .and_then(|digits| std::str::from_utf8(digits).ok())
        .and_then(|s| s.parse::<u64>().ok().filter(|value| value.to_string() == s))
        .filter(|value| *value > previous && *value <= last)
        .ok_or_else(|| "invalid spool sequence, pending records retained".into())
}

pub const PAUSED_STOP: &str = "stopped before the in-memory sample could be queued";

pub fn append_with_cursor(
    state: &Path,
    rows: Vec<String>,
    limit: usize,
    reliable: bool,
    cursor: Option<Vec<u8>>,
    mut wait: Option<&mut dyn FnMut() -> bool>,
) -> Result<AppendResult, String> {
    let path = state.join(SPOOL_FILE);
    if !reliable {
        if state.join("ack").try_exists().map_err(|e| e.to_string())? {
            return Err("an acknowledgment exists, restart with --reliable".into());
        }
        let rows = number_records(state, rows)?;
        let result =
            super::append_bounded(&path, &rows, limit).map_err(|e| format!("write spool: {e}"))?;
        if let Some(bytes) = cursor {
            save_cursor(state, &bytes)?;
        }
        return Ok(result);
    }
    let last = read_sequence(state)?;
    let mut ack = watermark(state, last)?;
    let mut data = read_spool(&path, limit).map_err(|e| format!("read spool: {e}"))?;
    // Hold just this sample until enough complete rows are acknowledged.
    // Polling again here would advance the process baseline or lose a log cursor.
    let count = rows.len();
    let mut batch = Vec::new();
    for (i, row) in rows.into_iter().enumerate() {
        let sequence = last
            .checked_add(i as u64 + 1)
            .ok_or("device sequence exhausted")?;
        let row = inject_sequence(row, sequence);
        if batch.len() + row.len() + 1 > limit {
            return Err("reliable spool full, one sample exceeds --max-bytes".into());
        }
        batch.extend_from_slice(row.as_bytes());
        batch.push(b'\n');
    }
    let needed = (data.len() + batch.len()).saturating_sub(limit);
    let mut required = 0;
    let mut confirmed = 0;
    let mut previous = 0;
    let mut records = 0;
    let mut receipt_valid = data.is_empty() && ack == last;
    for line in data.split_inclusive(|b| *b == b'\n') {
        let sequence = sequence_of(line, previous, last)?;
        // A reservation may have been interrupted before its row reached
        // disk. Only an actual retained row or a previously compacted prefix
        // can be acknowledged. Match the relay's queue inspection rule.
        receipt_valid |= sequence == ack || (previous == 0 && ack < sequence);
        previous = sequence;
        if sequence <= ack || confirmed < needed {
            confirmed += line.len();
            required = sequence;
        } else {
            records += 1;
        }
    }
    if !receipt_valid {
        return Err("acknowledgment outside retained rows, pending records retained".into());
    }
    let paused = required > ack;
    if paused {
        let pause = wait
            .as_mut()
            .ok_or("reliable spool full, pending records retained")?;
        eprintln!("Reliable spool full. Sampling paused until delivery resumes.");
        while ack < required {
            if !pause() {
                return Err(PAUSED_STOP.into());
            }
            let updated = watermark(state, last)?;
            if updated < ack {
                return Err("acknowledgment moved backwards, pending records retained".into());
            }
            ack = updated;
        }
        // One delivery can acknowledge many more rows than the minimum
        // required for this sample. Remove that entire confirmed prefix.
        let mut extra = 0;
        let mut covered = required;
        for line in data[confirmed..].split_inclusive(|b| *b == b'\n') {
            let sequence = sequence_of(line, covered, last)?;
            if sequence > ack {
                break;
            }
            covered = sequence;
            extra += line.len();
            records -= 1;
        }
        if covered != ack {
            return Err("acknowledgment outside retained rows, pending records retained".into());
        }
        confirmed += extra;
    }
    let checkpoint = cursor.as_deref().map(|bytes| (boundary(&data), bytes));
    data.drain(..confirmed);
    data.extend_from_slice(&batch);
    // Do not reserve (or publish) any part of an overflowing batch.
    reserve_sequences(state, count)?;
    if let Some((before, bytes)) = checkpoint {
        stage_cursor(state, before, boundary(&data), bytes)?;
    }
    write_private_atomic(&path, &data).map_err(|e| format!("write reliable spool: {e}"))?;
    if let Some((_, bytes)) = checkpoint {
        save_cursor(state, bytes)?;
        clear_pending(state)?;
    }
    if paused {
        eprintln!("Acknowledged records removed. Sampling resumed.");
    }
    Ok(AppendResult {
        bytes: data.len(),
        records: records + count,
        dropped: 0,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{prepare_state_dir, tests::TestDir, SEQUENCE_FILE};

    #[test]
    fn receipt_in_unpublished_gap_cannot_discard_pending_rows() {
        let dir = TestDir::new("ack-gap");
        let root = dir.path();
        prepare_state_dir(root).unwrap();
        write_private_atomic(&root.join(SEQUENCE_FILE), b"4\n").unwrap();
        let spool = b"{\"sequence\":1,\"kind\":\"a\"}\n{\"sequence\":3,\"kind\":\"b\"}\n";
        write_private_atomic(&root.join(SPOOL_FILE), spool).unwrap();
        let batch = vec![r#"{"kind":"next"}"#.to_string()];
        for ack in ["2\n", "4\n"] {
            write_private_atomic(&root.join("ack"), ack.as_bytes()).unwrap();
            assert!(append(root, batch.clone(), 4096, true).is_err());
            assert_eq!(read_sequence(root).unwrap(), 4);
            assert_eq!(read_spool(&root.join(SPOOL_FILE), 4096).unwrap(), spool);
        }
        write_private_atomic(&root.join("ack"), b"0\n").unwrap();
        let error = append_with_cursor(
            root,
            batch,
            70,
            true,
            None,
            Some(&mut || {
                write_private_atomic(&root.join("ack"), b"2\n").unwrap();
                true
            }),
        );
        assert!(error.is_err());
        assert_eq!(read_sequence(root).unwrap(), 4);
        assert_eq!(read_spool(&root.join(SPOOL_FILE), 4096).unwrap(), spool);
    }

    #[test]
    fn pause_preserves_the_exact_batch_and_never_frees_unconfirmed_rows() {
        let dir = TestDir::new("wait-ack");
        let root = dir.path();
        prepare_state_dir(root).unwrap();
        write_private_atomic(&root.join(SEQUENCE_FILE), b"0\n").unwrap();
        let batch = vec![r#"{"kind":"a"}"#.to_string(), r#"{"kind":"b"}"#.to_string()];
        append(root, batch, 80, true).unwrap();
        let before = read_spool(&root.join(SPOOL_FILE), 80).unwrap();
        let pending = vec![r#"{"kind":"once"}"#.to_string()];
        assert_eq!(
            append_with_cursor(root, pending.clone(), 80, true, None, Some(&mut || false))
                .unwrap_err(),
            PAUSED_STOP
        );
        let mut attempts = 0;
        let result = append_with_cursor(
            root,
            pending,
            80,
            true,
            None,
            Some(&mut || {
                assert_eq!(read_spool(&root.join(SPOOL_FILE), 80).unwrap(), before);
                assert_eq!(read_sequence(root).unwrap(), 2);
                attempts += 1;
                if attempts == 2 {
                    write_private_atomic(&root.join("ack"), b"1\n").unwrap();
                }
                attempts <= 2
            }),
        )
        .unwrap();
        assert_eq!(attempts, 2);
        assert_eq!(result.records, 2);
        assert_eq!(result.dropped, 0);
        let spool = fs::read_to_string(root.join(SPOOL_FILE)).unwrap();
        assert_eq!(
            spool,
            concat!(
                r#"{"sequence":2,"kind":"b"}"#,
                "\n",
                r#"{"sequence":3,"kind":"once"}"#,
                "\n"
            )
        );
        assert_eq!(read_sequence(root).unwrap(), 3);
    }

    #[test]
    fn interruption_on_either_side_of_spool_publication_recovers_the_correct_cursor() {
        let dir = TestDir::new("log-recovery");
        let root = dir.path();
        prepare_state_dir(root).unwrap();
        let before = b"{\"sequence\":1}\n";
        let after = b"{\"sequence\":1}\n{\"sequence\":2}\n";
        let spool = root.join(SPOOL_FILE);
        let mut cursor = vec![0; 60];
        cursor[..4].copy_from_slice(b"log1");
        write_private_atomic(&spool, before).unwrap();
        stage_cursor(root, boundary(before), boundary(after), &cursor).unwrap();
        recover_cursor(root, 4096).unwrap();
        assert!(!root.join("log.cursor").exists());
        assert!(!root.join("log.pending").exists());

        stage_cursor(root, boundary(before), boundary(after), &cursor).unwrap();
        write_private_atomic(&spool, after).unwrap();
        recover_cursor(root, 4096).unwrap();
        recover_cursor(root, 4096).unwrap();
        assert_eq!(fs::read(root.join("log.cursor")).unwrap(), cursor);
        assert!(!root.join("log.pending").exists());

        let mut other = cursor.clone();
        other[27] = 10;
        stage_cursor(root, boundary(before), boundary(after), &other).unwrap();
        write_private_atomic(&spool, b"{\"sequence\":3}\n").unwrap();
        assert!(recover_cursor(root, 4096).is_err());
        assert_eq!(fs::read(root.join("log.cursor")).unwrap(), cursor);
        let mut pending = fs::read(root.join("log.pending")).unwrap();
        pending[72] ^= 1;
        write_private_atomic(&root.join("log.pending"), &pending).unwrap();
        assert!(recover_cursor(root, 4096).unwrap_err().contains("checksum"));
        assert_eq!(fs::read(root.join("log.cursor")).unwrap(), cursor);
    }

    #[test]
    fn acknowledgement_prunes_only_the_confirmed_prefix_and_full_spool_survives_restart() {
        let dir = TestDir::new("reliable");
        let root = dir.path();
        prepare_state_dir(root).unwrap();
        write_private_atomic(&root.join(SEQUENCE_FILE), b"0\n").unwrap();
        let batch = vec![r#"{"kind":"a"}"#.to_string(), r#"{"kind":"b"}"#.to_string()];
        let initial = append(root, batch.clone(), 80, true).unwrap();
        assert_eq!(initial.records, 2);
        let before = read_spool(&root.join(SPOOL_FILE), 80).unwrap();
        assert!(append(root, batch.clone(), 80, true)
            .unwrap_err()
            .contains("full"));
        assert_eq!(read_sequence(root).unwrap(), 2);
        assert_eq!(read_spool(&root.join(SPOOL_FILE), 80).unwrap(), before);
        for invalid in ["x\n", "3\n", "2", "02\n", "1\n2\n"] {
            write_private_atomic(&root.join("ack"), invalid.as_bytes()).unwrap();
            assert!(append(root, batch.clone(), 80, true).is_err());
            assert_eq!(read_sequence(root).unwrap(), 2);
            assert_eq!(read_spool(&root.join(SPOOL_FILE), 80).unwrap(), before);
        }
        write_private_atomic(&root.join("ack"), b"1\n").unwrap();
        assert!(append(root, batch.clone(), 80, false).is_err());
        let output = append(root, batch, 80, true).unwrap();
        assert_eq!(output.records, 3);
        assert_eq!(output.dropped, 0);
        let spool = String::from_utf8(read_spool(&root.join(SPOOL_FILE), 80).unwrap()).unwrap();
        assert!(spool.starts_with("{\"sequence\":2,"));
        assert!(spool.contains("{\"sequence\":4,"));
        assert_eq!(read_sequence(root).unwrap(), 4);
    }
}
