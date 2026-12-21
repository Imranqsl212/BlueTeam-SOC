"""Exercise a distinct Linux 0.1.0 → 0.2.0 update in a disposable local guest.

Use two independently pinned archives. During development the second input
may instead be a platform.mjs build directory and its pinned setup digest.
No host collector, shared directories, downloads or external receiver.
"""

import argparse
from hashlib import sha256
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "ops" / "agent"))
import archive
from verify_linux import PAYLOADS, read_bundle

DOCKER = ["docker", "--context", "desktop-linux"]
IMAGE = "rust:1.88-slim-bookworm"


def pinned(path, checksum, source=False):
    if source and path.is_dir():
        archive.directory(path.absolute())
        files = archive.inputs(path, windows=False)
        arch = {"linux-arm64": "arm64", "linux-amd64": "amd64"}.get(path.name)
        archive.require(arch and sha256(files["bluesoc-setup"]).hexdigest() == checksum,
                        "Select linux-ARCH with the matching setup checksum.")
        kind = "setup"
    else:
        arch, _, files = read_bundle(path, checksum)
        kind = "archive"
    setup = files["bluesoc-setup"]
    hashes = {}
    for item in PAYLOADS:
        data = files[item]
        archive.require(len(data) >= 64 and data[:6] == b"\x7fELF\x02\x01"
                        and int.from_bytes(data[18:20], "little") == (183 if arch == "arm64" else 62),
                        "Expected a Linux executable matching the selected architecture.")
        archive.require(data in setup, "Missing embedded binary.")
        hashes[item] = sha256(data).hexdigest()
    return arch, setup, {**hashes, "pin_kind": kind, "pin": checksum}


def exercise(previous, current):
    arch, old, old_hash = previous
    other, new, new_hash = current
    archive.require(arch == other and all(old_hash[k] != new_hash[k] for k in PAYLOADS),
                    "Upgrade requires two distinct releases of the same architecture.")
    socket = subprocess.check_output(
        DOCKER + ["context", "inspect", "desktop-linux", "--format", "{{.Endpoints.docker.Host}}"],
        text=True, timeout=10)
    archive.require(socket.startswith("unix:///"), "Require a local Docker Desktop socket.")
    info = subprocess.check_output(
        DOCKER + ["image", "inspect", IMAGE, "--format",
                  "{{.Id}} {{.Os}} {{.Architecture}} {{json .Config.Volumes}}"],
        text=True, timeout=10)
    image_id, system, cpu, volumes = info.strip().split(" ", 3)
    archive.require(system == "linux" and cpu in ("arm64", "amd64") and json.loads(volumes) in (None, {}),
                    "Use the cached Linux lab image without volumes.")
    env = dict(os.environ, GOOS="linux", GOARCH=arch, CGO_ENABLED="0", GOPROXY="off",
               GOSUMDB="off", GOVCS="*:off", GOWORK="off", GOFLAGS="", GOTOOLCHAIN="local")
    with tempfile.TemporaryDirectory(prefix="blue-upgrade-") as tmp, tempfile.TemporaryFile() as stream:
        lab = Path(tmp) / "exercise"
        subprocess.run(["go", "test", "-c", "-p", "1", "-tags=bluesoc_upgrade", "-trimpath",
                        "-mod=readonly", "-buildvcs=false", "-o", lab, "./tests/agentlab"],
                       cwd=ROOT, env=env, check=True, timeout=150)
        # The guest receives three explicitly named executables over stdin.
        # No member name from a supplied archive is ever extracted.
        inputs = {"previous": old, "candidate": new, "exercise": lab.read_bytes()}
        sums = "".join(f"{sha256(data).hexdigest()}  {name}\n" for name, data in inputs.items())
        with tarfile.open(fileobj=stream, mode="w", format=tarfile.USTAR_FORMAT) as tar:
            for name, data in {**inputs, "SHA256SUMS": sums.encode("ascii")}.items():
                entry = tarfile.TarInfo(name)
                entry.size = len(data)
                entry.mode = 0o700 if name in inputs else 0o600
                tar.addfile(entry, io.BytesIO(data))
        stream.seek(0)
        args = ["run", "--rm", "-i", "--pull", "never", "--network", "none", "--user", "12000:12000",
                "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--pids-limit", "96",
                "--cpus", "1", "--memory", "512m", "--memory-swap", "512m", "-e", "BLUESOC_UPGRADE_LAB=isolated"]
        for prefix, hashes in (("PREVIOUS", old_hash), ("CURRENT", new_hash)):
            for role in ("agent", "endpoint"):
                args.extend(["-e", f"{prefix}_{role.upper()}={hashes['bluesoc-' + role]}"])
        print(json.dumps({"target": "linux-" + arch, "image_arch": cpu,
                          "translated": cpu != arch, "network": "none", "mounts": 0,
                          "previous": old_hash, "current": new_hash,
                          "test_sha256": sha256(inputs["exercise"]).hexdigest()}, sort_keys=True), flush=True)
        script = r"""
umask 077
test "$(id -u)" = 12000
test "$(awk '/^CapEff:/ {print $2}' /proc/self/status)" = 0000000000000000
test "$(awk '/^NoNewPrivs:/ {print $2}' /proc/self/status)" = 1
mkdir /tmp/exercise
cd /tmp/exercise
tar -xf -
sha256sum --status -c SHA256SUMS
head -1 /etc/os-release
exec ./exercise -test.v -test.timeout=85s
"""
        return subprocess.run(DOCKER + args + [image_id, "timeout", "95s", "sh", "-eu", "-c", script],
                              stdin=stream, timeout=110).returncode


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("previous_archive", type=Path)
    parser.add_argument("previous_sha256")
    parser.add_argument("current_archive_or_build", type=Path)
    parser.add_argument("current_sha256")
    opts = parser.parse_args()
    try:
        sys.exit(exercise(pinned(opts.previous_archive, opts.previous_sha256),
                          pinned(opts.current_archive_or_build, opts.current_sha256, source=True)))
    except archive.Invalid as error:
        sys.exit(str(error))
