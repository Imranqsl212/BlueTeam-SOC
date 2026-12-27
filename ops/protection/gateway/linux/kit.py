"""Stage a private Linux gateway exercise and package only a checked stage."""

import argparse
import io
import json
import os
from pathlib import Path
import re
import struct
import subprocess
import sys
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[4]
sys.path.insert(0, str(ROOT / "ops" / "distribution"))
import portable as pkg

ARCH = {"amd64": (62, "x86_64"), "arm64": (183, "aarch64")}
PROGRAMS = ("nginx", "blue-lab-gateway", "blue-gateway-check")
GUIDES = {
    "README.md": "docs/service-gateway-linux.md",
    "README.ru.md": "docs/service-gateway-linux.ru.md",
    "bin/blue-gateway-lab": "ops/protection/gateway/linux/blue-gateway-lab",
    "LICENSE": "LICENSE",
    "NOTICE": "NOTICE",
    "third_party/go.LICENSE": "third_party/go.LICENSE",
}
EXTRA = {"third_party/nginx.LICENSE", "third_party/musl.LICENSE", "third_party/zig.LICENSE"}
FILES = set(GUIDES) | EXTRA | {"bin/" + n for n in PROGRAMS} | {"manifest.json", "SOURCE_REVISION"}
SOURCES = ("go.mod", "go.sum", "internal/privatefs", "internal/servicegateway/client.go",
           "cmd/blue-lab-gateway", "tests/servicegateway")


def committed(revision, name):
    data = pkg.git("show", "--no-ext-diff", "--no-textconv", f"{revision}:{name}")
    pkg.require(0 < len(data) <= 2 << 20 and b"\0" not in data and data.decode("utf-8").strip(),
                "Expected a committed text file.")
    return data


def selected_revision(args):
    rev = args.revision or pkg.head()
    pkg.require(re.fullmatch(r"(?:[a-f0-9]{40}|[a-f0-9]{64})", rev), "Use a full local Git revision.")
    pkg.require(pkg.git("rev-parse", "--verify", rev + "^{commit}").decode("ascii").strip() == rev,
                "The requested commit must be available locally.")
    for name in ("ops/protection/gateway/linux/kit.py", "ops/distribution/portable.py"):
        pkg.require(pkg.snapshot(ROOT / name) == committed(rev, name), "Use the packaging tools from the selected commit.")
    return rev


def pinned(revision):
    script = committed(revision, "ops/protection/gateway/build-nginx.sh").decode("utf-8")
    version = re.search(r"(?m)^version=([0-9]+[.][0-9]+[.][0-9]+)$", script)
    digest = re.search(r"(?m)^digest=([0-9a-f]{64})$", script)
    pkg.require(version and digest, "Missing pinned Nginx release.")
    return version[1], digest[1]


def static_elf(data, arch):
    pkg.require(len(data) >= 64 and data[:7] == b"\x7fELF\x02\x01\x01" and data[7] in (0, 3)
                and struct.unpack_from("<HH", data, 16) == (2, ARCH[arch][0]),
                "Expected a 64-bit Linux executable for the selected architecture.")
    offset = struct.unpack_from("<Q", data, 32)[0]
    size, count = struct.unpack_from("<HH", data, 54)
    pkg.require(size == 56 and 0 < count < 256 and 64 <= offset <= len(data) - size * count,
                "Invalid ELF program headers.")
    kinds = {struct.unpack_from("<I", data, offset + size * i)[0] for i in range(count)}
    pkg.require(1 in kinds and not kinds.intersection({2, 3}), "Use only statically linked programs.")
    private = (b"/" + b"Users/", b"/private/" + b"tmp/", b"/var/" + b"folders/", b"/.work/",
               os.fsencode(ROOT), os.fsencode(Path.home()))
    pkg.require(not any(path in data for path in private if len(path) > 1),
                "Rebuild with trimmed paths and without debug information.")


def go_programs(revision, arch, output):
    # Build from the selected Git objects. Do not copy a working tree, a
    # module cache, a service directory or any operator configuration.
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        root = Path(tmp)
        listing = pkg.git("ls-tree", "-r", "--name-only", "-z", revision, "--", *SOURCES)
        for raw in listing.rstrip(b"\0").split(b"\0"):
            name = raw.decode("ascii")
            pkg.require(re.fullmatch(r"[a-zA-Z0-9._/-]+", name) and not name.startswith("/")
                        and ".." not in name, "Unexpected source path.")
            if name.endswith((".go", ".mod", ".sum")):
                file = root / name
                file.parent.mkdir(parents=True, exist_ok=True)
                file.write_bytes(committed(revision, name))
        env = {k: os.environ[k] for k in ("PATH", "HOME", "TMPDIR", "GOCACHE") if k in os.environ}
        env.update(CGO_ENABLED="0", GOOS="linux", GOARCH=arch, GOAMD64="v1", GOARM64="v8.0",
                   GOENV="off", GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off", GOMAXPROCS="1")
        options = ["-p", "1", "-trimpath", "-buildvcs=false", "-mod=readonly", "-ldflags=-s -w -buildid="]
        built = {}
        for binary, action, source in (
            ("blue-lab-gateway", ["build"], "./cmd/blue-lab-gateway"),
            ("blue-gateway-check", ["test", "-c"], "./tests/servicegateway"),
        ):
            path = root / binary
            subprocess.run(["go", *action, *options, "-o", path, source], cwd=root, env=env,
                           stdin=subprocess.DEVNULL, check=True, timeout=240)
            built["bin/" + binary] = pkg.snapshot(path)
        return built


def checksums(files):
    return "".join(f"{pkg.sha(data)}  {name}\n" for name, data in sorted(files.items())).encode("ascii")


def metadata(revision, arch, files):
    version, digest = pinned(revision)
    for name in PROGRAMS:
        static_elf(files["bin/" + name], arch)
    pkg.require(("nginx/" + version).encode() in files["bin/nginx"], "Unexpected Nginx version.")
    result = {
        "scope": "isolated-loopback-gateway", "signed": False, "revision": revision,
        "target": "linux-" + arch, "nginx": version, "nginx_source_sha256": digest,
        "default_lease_seconds": 600, "short_checks_seconds": [2, 4],
        "programs": {name: pkg.sha(files["bin/" + name]) for name in PROGRAMS},
    }
    return (json.dumps(result, sort_keys=True, indent=2) + "\n").encode("ascii")


def stage(args):
    rev = selected_revision(args)
    version, digest = pinned(rev)
    source = pkg.snapshot(args.source)
    pkg.require(pkg.sha(source) == digest, "Use the pinned Nginx source archive.")
    binary = pkg.snapshot(args.cache / "nginx")
    record = pkg.snapshot(args.cache / "nginx.sha256").decode("ascii").strip()
    pkg.require(record == f"stripped-1 {digest} {pkg.sha(binary)}",
                "Nginx build receipt does not match the source and executable.")
    files = {key: committed(rev, name) for key, name in GUIDES.items()}
    files["SOURCE_REVISION"] = (rev + "\n").encode("ascii")
    files["bin/nginx"] = binary
    with tarfile.open(fileobj=io.BytesIO(source), mode="r:gz") as archive:
        notice = archive.getmember(f"nginx-{version}/LICENSE")
        pkg.require(notice.isfile() and 0 < notice.size < 65536, "Missing Nginx license.")
        files["third_party/nginx.LICENSE"] = archive.extractfile(notice).read()
    files["third_party/musl.LICENSE"] = pkg.snapshot(args.zig_root / "lib/libc/musl/COPYRIGHT")
    files["third_party/zig.LICENSE"] = pkg.snapshot(args.zig_root / "LICENSE")
    files.update(go_programs(rev, args.arch, args.output))
    files["manifest.json"] = metadata(rev, args.arch, files)
    pkg.require(set(files) == FILES, "Incomplete stage.")
    files["SHA256SUMS"] = checksums(files)
    args.output.mkdir(mode=0o700)
    for name, body in files.items():
        path = args.output / name
        path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        with path.open("xb") as file:
            file.write(body)
            os.fchmod(file.fileno(), 0o700 if name.startswith("bin/") else 0o600)
    return {"status": "STAGED", "revision": rev, "sha256sums": pkg.sha(files["SHA256SUMS"])}


def proof(raw, digest, target):
    pkg.require(len(raw) <= 2048, "Expected the short gateway check result.")
    result = json.loads(raw, object_pairs_hook=pkg.unique_object, parse_constant=pkg.invalid_number)
    expected = {"profile": "gateway-linux-v1", "status": "PASS", "checks": 8,
                "machine": ARCH[target][1], "sha256sums": digest}
    if target == "amd64" and isinstance(result, dict) and result.get("machine") == "aarch64":
        expected["machine"] = "aarch64"
    pkg.require(result == expected and type(result["checks"]) is int, "Missing or mismatched Linux proof.")
    return result["machine"]


def package(args):
    rev = selected_revision(args)
    files = {name: pkg.snapshot(args.stage / name) for name in FILES}
    pkg.require(files["SOURCE_REVISION"] == (rev + "\n").encode("ascii") and
                all(files[key] == committed(rev, source) for key, source in GUIDES.items()),
                "The stage must match this exact checkout revision.")
    pkg.require(files["manifest.json"] == metadata(rev, args.arch, files),
                "Check the executable digests and source pin.")
    expected = checksums(files)
    pkg.require(expected == pkg.snapshot(args.stage / "SHA256SUMS"), "Stage contents changed.")
    evidence = pkg.snapshot(args.evidence)
    machine = proof(evidence, pkg.sha(expected), args.arch)
    prefix = "blue-soc-gateway-lab-linux-" + args.arch
    timestamp = int(pkg.git("show", "-s", "--format=%ct", rev).strip())
    args.output.mkdir(mode=0o700)
    path = args.output / (prefix + ".tar.gz")
    with path.open("x+b") as stream:
        result = pkg.archive(stream, prefix, files, timestamp)
    with path.with_suffix(".gz.sha256").open("x", encoding="ascii") as stream:
        stream.write(result["sha256"] + "  " + path.name + "\n")
    with (args.output / (prefix + ".check.json")).open("xb") as stream:
        stream.write(evidence)
    return {**result, "revision": rev, "target": args.arch, "host_machine": machine,
            "emulated": machine != ARCH[args.arch][1]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=ARCH, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--revision", help="Full local commit ID, defaults to HEAD")
    cmd = parser.add_subparsers(dest="command", required=True)
    first = cmd.add_parser("stage")
    for name in ("cache", "source", "zig-root"):
        first.add_argument("--" + name, type=Path, required=True)
    second = cmd.add_parser("package")
    second.add_argument("--stage", type=Path, required=True)
    second.add_argument("--evidence", type=Path, required=True)
    args = parser.parse_args()
    os.umask(0o077)
    try:
        pkg.require(Path.cwd() == ROOT and os.geteuid() != 0, "Run in the source root as an ordinary user.")
        pkg.require(args.output.is_absolute() and args.output.name and not args.output.exists(),
                    "Use a fresh absolute output directory.")
        with pkg.directory(args.output.parent):
            result = stage(args) if args.command == "stage" else package(args)
        print(json.dumps(result, sort_keys=True))
    except (pkg.Invalid, OSError, ValueError, KeyError, tarfile.TarError, subprocess.SubprocessError) as e:
        parser.exit(1, str(e) + "\n" if isinstance(e, pkg.Invalid)
                    else "Check the local inputs, build tools and complete test evidence.\n")


if __name__ == "__main__":
    main()
