"""Emit one Blue SOC JSONL observation for one authorized local artifact."""

import argparse
from datetime import datetime, timezone
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile


MAX_ARTIFACT = 512 * 1024
MAX_RULE = 8192
ALIAS = re.compile(r"[A-Za-z0-9][A-Za-z0-9_-]{0,62}")
STAMP = re.compile(r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,6})?Z")
WORKER = Path(__file__).with_name("_worker.py").resolve()


class ReviewError(Exception):
    """Report a bounded error without including private paths or file bytes."""


def bounded_read(path, limit):
    resolved = path.resolve(strict=True)
    if resolved.parts[1:2] in (("dev",), ("proc",), ("sys",)):
        raise ReviewError("Device, process and system paths are unsupported.")
    original = path.lstat()
    if not stat.S_ISREG(original.st_mode):
        raise ReviewError("Select a regular local file, without a symlink.")
    flags = os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK
    with os.fdopen(os.open(path, flags), "rb") as stream:
        before = os.fstat(stream.fileno())
        if not stat.S_ISREG(before.st_mode) or not os.path.samestat(before, original):
            raise ReviewError("The selected file changed before reading.")
        if before.st_size < 1 or before.st_size > limit:
            raise ReviewError(f"Expected a file of 1–{limit} bytes.")
        data = stream.read(limit + 1)
        after = os.fstat(stream.fileno())
        if (len(data) != before.st_size or after.st_size != before.st_size
                or before.st_mtime_ns != after.st_mtime_ns or before.st_ctime_ns != after.st_ctime_ns):
            raise ReviewError("The selected file changed while reading.")
    return data


def matches(rule, data):
    # Only the length-delimited bytes go to the matcher. There are no
    # artifact paths or inherited application credentials in its arguments.
    payload = len(rule).to_bytes(4, "big") + rule + data
    with tempfile.TemporaryDirectory() as work:
        try:
            result = subprocess.run(
                [sys.executable, "-I", "-B", str(WORKER)], input=payload,
                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                env={"LC_ALL": "C"}, cwd=work, close_fds=True, timeout=4,
                check=False,
            )
        except subprocess.TimeoutExpired as exc:
            raise ReviewError("Worker timed out. No result was recorded.") from exc
    if result.returncode == 0:
        return True
    if result.returncode == 10:
        return False
    if result.returncode == 11:
        raise ReviewError("Expected one reviewed, literal-only YARA rule. See the example.")
    if result.returncode == 12:
        raise ReviewError("The isolated worker requires yara-python 4.5.4.")
    raise ReviewError("Worker failed or exceeded a resource limit. No result was recorded.")


def canonical(record):
    return json.dumps(record, sort_keys=True, separators=(",", ":"))


def review(artifact, rule, host_alias, evidence_id, observed):
    if not ALIAS.fullmatch(host_alias) or not ALIAS.fullmatch(evidence_id):
        raise ReviewError("Use simple aliases of 1–63 letters, digits, hyphens or underscores.")
    if not STAMP.fullmatch(observed):
        raise ReviewError("Use a UTC observation time such as 2026-03-10T09:00:00Z.")
    try:
        instant = datetime.fromisoformat(observed)
    except ValueError as exc:
        raise ReviewError("Invalid observation time.") from exc
    rule_bytes = bounded_read(rule, MAX_RULE)
    data = bounded_read(artifact, MAX_ARTIFACT)
    timestamp = instant.astimezone(timezone.utc).isoformat().replace("+00:00", "Z")
    event = {
        "kind": "artifact_review", "product": "soc-artifacts", "host": host_alias,
        "ts": timestamp, "observed": timestamp, "evidence_id": evidence_id,
        "artifact_sha256": sha256(data).hexdigest(), "artifact_bytes": len(data),
        "rule_sha256": sha256(rule_bytes).hexdigest(), "engine": "yara-python/4.5.4",
        "matched": matches(rule_bytes, data),
    }
    event["id"] = "review-" + sha256(canonical(event).encode("ascii")).hexdigest()
    return canonical(event)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--artifact", type=Path, required=True)
    parser.add_argument("--rule", type=Path, required=True)
    parser.add_argument("--host-alias", required=True)
    parser.add_argument("--evidence-id", required=True)
    parser.add_argument("--observed", required=True, help="Observation time in UTC, ending in Z")
    args = parser.parse_args()
    try:
        print(review(**vars(args)))
    except ReviewError as exc:
        parser.exit(2, str(exc) + "\n")
    except (OSError, RuntimeError):
        parser.exit(2, "Could not read the selected files or start the worker.\n")


if __name__ == "__main__":
    main()
