"""Check a pinned Linux bundle locally. Exercise only in the opt-in Team lab."""

import argparse
from hashlib import sha256
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile
import zlib

sys.path.insert(0, str(Path(__file__).resolve().parent))
from archive import DOCS, MANIFEST, Invalid, directory, mode, require, snapshot

ROOT = Path(__file__).resolve().parents[2]
PAYLOADS = ("bluesoc-setup", "bluesoc-agent", "bluesoc-endpoint")


def read_bundle(path: Path, checksum: str) -> tuple[str, bytes, dict[str, bytes]]:
    """Read only the fixed USTAR layout emitted by archive.py, without extracting paths."""
    match = re.fullmatch(r"(blue-soc-agent-linux-(arm64|amd64))\.tar\.gz", path.name)
    require(match is not None, "Expected a Linux amd64 or arm64 agent archive.")
    require(re.fullmatch(r"[a-f0-9]{64}", checksum), "Supply the trusted lower-case SHA-256.")
    prefix, arch = match.groups()
    try:
        directory(path.absolute().parent)
        raw = snapshot(path, 64 << 20)
        require(sha256(raw).hexdigest() == checksum, "Archive digest mismatch.")
        inflater = zlib.decompressobj(16 + zlib.MAX_WBITS)
        data = inflater.decompress(raw, (96 << 20) + 1)
        require(len(data) <= 96 << 20 and inflater.eof and not inflater.unused_data,
                "Expected one complete bounded gzip member.")
        offset = 0
        files = {}
        for name in [*sorted(DOCS.union(PAYLOADS)), MANIFEST]:
            header = data[offset:offset + tarfile.BLOCKSIZE]
            entry = tarfile.TarInfo.frombuf(header, "ascii", "strict")
            limit = 4096 if name == MANIFEST else (64 if name in PAYLOADS else 2) << 20
            require(0 < entry.size <= limit, "Invalid bundle member size.")
            expected = tarfile.TarInfo(prefix + "/" + name)
            expected.size = entry.size
            expected.mode = mode(name)
            require(header == expected.tobuf(tarfile.USTAR_FORMAT), "Unexpected archive member or metadata.")
            offset += tarfile.BLOCKSIZE
            end = offset + entry.size
            files[name] = data[offset:end]
            offset = (end + 511) // 512 * 512
            require(offset <= len(data) and not any(data[end:offset]), "Invalid tar member padding.")
        tail = data[offset:]
        require(len(data) % tarfile.RECORDSIZE == 0 and 1024 <= len(tail) < 1024 + tarfile.RECORDSIZE
                and not any(tail), "Unexpected trailing tar data.")
        hashes = "".join(f"{sha256(b).hexdigest()}  {k}\n" for k, b in files.items() if k != MANIFEST)
        require(files[MANIFEST] == hashes.encode("ascii"), "Internal checksum mismatch.")
        return arch, raw, files
    except (OSError, EOFError, ValueError, tarfile.TarError, zlib.error) as exc:
        raise Invalid("Cannot read the selected agent archive.") from exc


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("archive", type=Path)
    parser.add_argument("sha256", help="independently trusted archive digest")
    parser.add_argument("--exercise", action="store_true",
                        help="run the disposable two-device Team browser test after verification")
    args = parser.parse_args()
    arch, raw, files = read_bundle(args.archive, args.sha256)
    print(f"Verified Linux {arch} archive and {len(files) - 1} file digests.", flush=True)
    if not args.exercise:
        return
    with tempfile.TemporaryDirectory(prefix="blue-proof-") as tmp:
        # Only the two explicitly named, hash-checked inputs leave memory.
        # Neither is executed on the host. The lab transports setup to Docker.
        setup = Path(tmp) / PAYLOADS[0]
        archive = Path(tmp) / args.archive.name
        for dest, data in ((setup, files[PAYLOADS[0]]), (archive, raw)):
            with dest.open("xb") as output:
                output.write(data)
            os.chmod(dest, 0o600)
        hashes = [sha256(files[name]).hexdigest() for name in PAYLOADS]
        result = subprocess.run(["node", "tests/browser/team-fleet.mjs", "--linux-setup", arch,
                                 str(setup), *hashes, "--archive", str(archive), args.sha256], cwd=ROOT)
        sys.exit(result.returncode)


if __name__ == "__main__":
    try:
        main()
    except Invalid as exc:
        sys.exit(str(exc))
