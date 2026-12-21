"""Run versions.mjs from three approved server snapshots and one old Linux bundle."""
import argparse
import hashlib
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "ops" / "agent"))
from verify_linux import PAYLOADS, read_bundle

def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--server", nargs=2, action="append", metavar=("FILE", "SHA256"), required=True)
    parser.add_argument("--bundle", nargs=2, metavar=("FILE", "SHA256"), required=True)
    args = parser.parse_args()
    if len(args.server) != 3:
        parser.error("pass three versions in chronological order")
    arch, _, files = read_bundle(Path(args.bundle[0]), args.bundle[1])
    with tempfile.TemporaryDirectory(prefix="upgrade-input-") as tmp:
        setup = Path(tmp) / PAYLOADS[0]
        setup.write_bytes(files[PAYLOADS[0]])
        setup.chmod(0o600)
        hashes = [hashlib.sha256(files[key]).hexdigest() for key in PAYLOADS]
        servers = [item for path, digest in args.server for item in (str(Path(path).resolve()), digest)]
        return subprocess.run(["node", "tests/teamupgrade/versions.mjs", *servers, "--linux-setup", arch,
                               str(setup), *hashes], cwd=ROOT, timeout=195).returncode

if __name__ == "__main__":
    sys.exit(main())
