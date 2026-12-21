"""Offline Windows EVTX to the Lite Sysmon JSONL profile. POSIX only."""

import argparse
import datetime
import hashlib
import io
import json
import os
from pathlib import Path
import re
import resource
import stat
import subprocess
import sys
import tempfile
import unicodedata
import uuid
from importlib.metadata import version

MAX_CHUNKS = 128
MAX_INPUT = 4096 + 65536 * MAX_CHUNKS
MAX_OUTPUT = 4 << 20
MAX_RECORDS = 10000
MAX_RECORD = 256 << 10
TIMESTAMP = re.compile(
    r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,9})?Z"
)
GUID = re.compile(r"[a-fA-F0-9]{8}(?:-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}")


def unique(items):
    result = {}
    seen = set()
    for key, value in items:
        if key.casefold() in seen:
            raise ValueError("ambiguous JSON key")
        seen.add(key.casefold())
        result[key] = value
    return result


def text(value):
    if (not isinstance(value, str) or not value.strip() or len(value.encode()) > 512
            or any(unicodedata.category(char) == "Cc" for char in value)):
        raise ValueError("invalid event field")
    return value


def number(value):
    if isinstance(value, dict):
        value = value["#text"]
    if not re.fullmatch(r"[0-9]{1,20}", str(value)) or int(value) >= 1 << 64:
        raise ValueError("invalid event number")
    return int(value)


def project(record, digest):
    """Map only fields consumed by the typed Sysmon reader. Ignore non-target records."""
    raw = record["data"]
    if len(raw.encode()) > MAX_RECORD or record.get("recovered", False):
        raise ValueError("unexpected record")
    event = json.loads(raw, object_pairs_hook=unique)["Event"]
    system = event["System"]
    provider = text(system["Provider"]["#attributes"]["Name"])
    if provider != "Microsoft-Windows-Sysmon" or number(system["EventID"]) != 1:
        return None
    record_id = number(system["EventRecordID"])
    if not record_id or record_id != number(record["event_record_id"]):
        raise ValueError("inconsistent record ID")
    ts = text(system["TimeCreated"]["#attributes"]["SystemTime"])
    if not TIMESTAMP.fullmatch(ts):
        raise ValueError("expected a UTC event time")
    datetime.datetime.fromisoformat(ts)
    fields = event["EventData"]
    data = {"Image": text(fields["Image"])}
    for key in ("ProcessGuid", "ParentProcessGuid"):
        if key == "ParentProcessGuid" and fields.get(key) in (None, ""):
            continue
        guid = text(fields[key])
        if guid.startswith("{") and guid.endswith("}"):
            guid = guid[1:-1]
        if not GUID.fullmatch(guid) or not uuid.UUID(guid).int:
            raise ValueError("invalid process GUID")
        data[key] = guid.lower()
    for key in ("ParentImage", "User"):
        if fields.get(key) not in (None, ""):
            data[key] = text(fields[key])
    return {
        "System": {
            "Provider": {"Name": provider}, "EventID": 1, "EventRecordID": record_id,
            "TimeCreated": {"SystemTime": ts}, "Computer": text(system["Computer"]),
        },
        "EventData": data,
        "EVTX": {
            "sha256": digest, "record_id": record_id,
            "json_sha256": hashlib.sha256(raw.encode()).hexdigest(),
            "parser": "evtx/0.18.0",
        },
    }


def convert(data):
    """Read an immutable bounded snapshot, without sidecars or carving."""
    from evtx import PyEvtxParser

    if version("evtx") != "0.18.0":
        raise ValueError("unsupported parser version")
    size = len(data)
    if not 4096 < size <= MAX_INPUT or (size - 4096) % 65536:
        raise ValueError("invalid EVTX file size")
    parser = PyEvtxParser(io.BytesIO(data), number_of_threads=1, validate_checksums=True)
    header = parser.header
    if (not header.checksum_valid or header.is_dirty or header.major_version != 3
            or header.chunk_count != (size - 4096) // 65536):
        raise ValueError("unsupported EVTX header")
    digest = hashlib.sha256(data).hexdigest()
    lines = io.BytesIO()
    seen = set()
    skipped = 0
    for count, record in enumerate(parser.records_json(), 1):
        if count > MAX_RECORDS:
            raise ValueError("record limit exceeded")
        row = project(record, digest)
        if row is None:
            skipped += 1
            continue
        record_id = row["System"]["EventRecordID"]
        if record_id in seen:
            raise ValueError("duplicate record number")
        seen.add(record_id)
        line = json.dumps(row, ensure_ascii=False, separators=(",", ":")).encode() + b"\n"
        if lines.tell() + len(line) > MAX_OUTPUT:
            raise ValueError("output exceeds limit")
        lines.write(line)
    if not seen:
        raise ValueError("no supported Sysmon events")
    return lines.getvalue(), skipped


def worker():
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
    resource.setrlimit(resource.RLIMIT_CPU, (8, 8))
    if sys.platform.startswith("linux"):
        resource.setrlimit(resource.RLIMIT_AS, (512 << 20, 512 << 20))
    data = sys.stdin.buffer.read(MAX_INPUT + 1)
    output, skipped = convert(data)
    sys.stdout.buffer.write(str(skipped).encode() + b"\n" + output)


def snapshot(path):
    fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW)
    with os.fdopen(fd, "rb") as stream:
        before = os.fstat(fd)
        if not stat.S_ISREG(before.st_mode) or not 0 < before.st_size <= MAX_INPUT:
            raise ValueError("expected a small regular file")
        data = stream.read(MAX_INPUT + 1)
        if len(data) != before.st_size or before.st_mtime_ns != os.fstat(fd).st_mtime_ns:
            raise ValueError("input changed while reading")
        return data


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("input", type=Path)
    parser.add_argument("output", type=Path, help="new .jsonl file, never overwrites")
    args = parser.parse_args()
    try:
        data = snapshot(args.input)
        proc = subprocess.run(
            [sys.executable, "-I", "-B", str(Path(__file__).resolve()), "--worker"],
            input=data, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
            timeout=15, check=True, env={"LC_ALL": "C"},
        )
        skipped, lines = proc.stdout.split(b"\n", 1)
        if not skipped.isdigit() or not 0 < len(lines) <= MAX_OUTPUT:
            raise ValueError("unexpected worker response")
        # A hard link publishes a fully written file, with no overwrite race.
        with tempfile.NamedTemporaryFile(dir=args.output.parent, prefix=".evtx-") as stream:
            stream.write(lines)
            stream.flush()
            os.fsync(stream.fileno())
            os.link(stream.name, args.output)
        count = lines.count(b"\n")
        print(f"Exported {count} records. Skipped {int(skipped)} unrelated records.")
        return 0
    except FileExistsError:
        print("Output already exists. Choose a new file.", file=sys.stderr)
    except subprocess.TimeoutExpired:
        print("EVTX conversion exceeded 15 seconds.", file=sys.stderr)
    except subprocess.CalledProcessError:
        print("Conversion failed. Check evtx 0.18.0, record format, checksums and limits.", file=sys.stderr)
    except (OSError, ValueError):
        print("Check the input file, size limit and output directory.", file=sys.stderr)
    return 1


if __name__ == "__main__":
    if sys.argv[1:] == ["--worker"]:
        worker()
    else:
        sys.exit(main())
