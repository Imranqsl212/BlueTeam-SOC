"""Create two unsigned, local ARM64 archives from approved binary snapshots."""

import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tarfile
from contextlib import contextmanager


LIMIT = 96 << 20
TEXT_LIMIT = 2 << 20
EXPANDED_LIMIT = 160 << 20
PRODUCTS = ("bluesoc", "bluesoc-agent", "bluesoc-endpoint")
LICENSES = ("go", "go-sqlite3", "lib-pq", "lucide-react", "react", "react-dom", "scheduler", "yaml")
MATERIALS = {
    "LICENSE": "LICENSE",
    "NOTICE": "NOTICE",
    "RUN.md": "docs/portable.md",
    "RUN.ru.md": "docs/portable.ru.md",
    "third_party/yaml.NOTICE": "third_party/yaml.NOTICE",
    **{f"third_party/{n}.LICENSE": f"third_party/{n}.LICENSE" for n in LICENSES},
}
DIRECTORY = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW


class Invalid(Exception):
    pass


def require(ok, message):
    if not ok:
        raise Invalid(message)


def git(*args):
    env = {
        "PATH": os.environ.get("PATH", os.defpath),
        "LC_ALL": "C",
        "GIT_CONFIG_NOSYSTEM": "1",
        "GIT_CONFIG_GLOBAL": os.devnull,
        "GIT_NO_LAZY_FETCH": "1",
        "GIT_ALLOW_PROTOCOL": "",
        "GIT_NO_REPLACE_OBJECTS": "1",
        "GIT_TERMINAL_PROMPT": "0",
    }
    proc = subprocess.run(
        ["git", "--no-optional-locks", "--no-pager", "-c", "core.fsmonitor=false", *args],
        env=env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
        timeout=30, check=False,
    )
    require(proc.returncode == 0, "Cannot read the required local Git commit or blob.")
    return proc.stdout


def head():
    revision = git("rev-parse", "--verify", "HEAD^{commit}").strip().decode("ascii")
    require(re.fullmatch(r"(?:[a-f0-9]{40}|[a-f0-9]{64})", revision), "Invalid HEAD.")
    return revision


def materials(revision):
    # Use the immutable commit for every show, even if HEAD moves mid-run.
    listing = git("ls-tree", "-lz", revision, "--", *MATERIALS.values())
    sizes = {}
    for record in listing.split(b"\0"):
        if not record:
            continue
        meta, path = record.decode("ascii").split("\t", 1)
        mode, kind, _, size = meta.split()
        require(mode in ("100644", "100755") and kind == "blob", "Expected a regular Git blob.")
        require(0 < int(size) <= TEXT_LIMIT, "Invalid committed file size.")
        sizes[path] = int(size)
    require(set(sizes) == set(MATERIALS.values()), "Required notices or portable guides missing from HEAD.")
    files = {"SOURCE_REVISION": (revision + "\n").encode("ascii")}
    for name, path in MATERIALS.items():
        data = git("show", "--no-ext-diff", "--no-textconv", f"{revision}:{path}")
        require(len(data) == sizes[path], "Unexpected committed file size.")
        require(b"\0" not in data and data.decode("utf-8").strip(), "Invalid committed text.")
        files[name] = data
    return files


@contextmanager
def directory(path):
    """Open every component relative to a pinned directory without following links."""
    require(".." not in path.parts, "Parent traversal is not allowed.")
    fd = os.open(path.anchor or ".", DIRECTORY)
    try:
        for part in path.parts[1 if path.anchor else 0:]:
            child = os.open(part, DIRECTORY, dir_fd=fd)
            os.close(fd)
            fd = child
        yield fd
    finally:
        os.close(fd)


def identity(info):
    return (info.st_dev, info.st_ino, info.st_nlink, info.st_size, info.st_mtime_ns, info.st_ctime_ns)


def snapshot(path):
    # Hash and archive the same bytes, never a second open by filename.
    with directory(path.parent) as parent:
        before = os.stat(path.name, dir_fd=parent, follow_symlinks=False)
        require(stat.S_ISREG(before.st_mode) and before.st_nlink == 1, "Expected a regular input without links.")
        require(0 < before.st_size <= LIMIT, "Each input must be nonempty and at most 96 MiB.")
        fd = os.open(path.name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=parent)
        with os.fdopen(fd, "rb") as source:
            require(identity(before) == identity(os.fstat(fd)), "Input changed during selection.")
            data = source.read(before.st_size + 1)
            require(len(data) == before.st_size and identity(before) == identity(os.fstat(fd)),
                    "Input changed during verification.")
            return data


def unique_object(pairs):
    obj = dict(pairs)
    require(len(obj) == len(pairs), "Duplicate field in Linux proof.")
    return obj


def invalid_number(_):
    raise Invalid("Invalid JSON number in Linux proof.")


def linux_proof(path, revision):
    line = snapshot(path).rstrip(b"\r\n").rsplit(b"\n", 1)[-1]
    report = json.loads(line.decode("utf-8"), object_pairs_hook=unique_object, parse_constant=invalid_number)
    require(isinstance(report, dict) and report.get("result") == "PASS" and report.get("mode") == "save",
            "Expected a final passing Linux save record.")
    require(report.get("revision") == revision, "Linux proof does not match HEAD.")
    hashes = report.get("binary_sha256")
    require(isinstance(hashes, dict) and set(hashes) == set(PRODUCTS), "Expected exactly three Linux digests.")
    return hashes


def sha(data):
    return hashlib.sha256(data).hexdigest()


def binary(path, digest, platform):
    require(isinstance(digest, str) and re.fullmatch(r"[0-9a-fA-F]{64}", digest), "Invalid SHA-256.")
    data = snapshot(path)
    require(sha(data) == digest.lower(), f"SHA-256 mismatch for {platform} binary.")
    if platform == "darwin":
        require(len(data) >= 32 and data[:8] == bytes.fromhex("cffaedfe0c000001")
                and data[12:16] == bytes.fromhex("02000000"), "Expected ARM64 Mach-O executable.")
    else:
        require(len(data) >= 64 and data[:7] == bytes.fromhex("7f454c46020101") and data[7] in (0, 3)
                and data[16:20] in (bytes.fromhex("0200b700"), bytes.fromhex("0300b700")),
                "Expected Linux ARM64 ELF executable.")
    return data


def archive(output, prefix, files, timestamp):
    checksums = "".join(f"{sha(data)}  {name}\n" for name, data in sorted(files.items()))
    members = {**files, "SHA256SUMS": checksums.encode("ascii")}
    # Match the independent inspector's bounds, including headers, alignment,
    # end markers and the final USTAR record padding.
    blocks = 2 + sum(1 + (len(data) + 511) // 512 for data in members.values())
    require((blocks + 19) // 20 * tarfile.RECORDSIZE <= EXPANDED_LIMIT, "Archive expansion limit exceeded.")
    with gzip.GzipFile(filename="", fileobj=output, mode="wb", mtime=0, compresslevel=9) as gz:
        with tarfile.open(fileobj=gz, mode="w|", format=tarfile.USTAR_FORMAT) as tar:
            for name, data in sorted(members.items()):
                info = tarfile.TarInfo(f"{prefix}/{name}")
                info.mode = 0o755 if name.startswith("bin/") else 0o644
                info.mtime = timestamp
                info.size = len(data)
                tar.addfile(info, io.BytesIO(data))
    output.flush()
    os.fsync(output.fileno())
    size = output.tell()
    require(size <= LIMIT, "Compressed archive exceeds 96 MiB.")
    output.seek(0)
    digest = hashlib.sha256()
    for chunk in iter(lambda: output.read(1 << 20), b""):
        digest.update(chunk)
    return {"sha256": digest.hexdigest(), "bytes": size}


def publish(name, revision, timestamp, shared, platforms):
    work = Path(".work")
    work.mkdir(mode=0o700, exist_ok=True)
    with directory(work) as parent:
        st = os.fstat(parent)
        require(st.st_uid == os.geteuid() and not st.st_mode & 0o022, "Unsafe .work directory.")
        # An exclusive mkdir, never a rename over a pre-existing directory.
        os.mkdir(name, 0o700, dir_fd=parent)
        dest = os.open(name, DIRECTORY, dir_fd=parent)
        created = {}
        result = {}
        try:
            output_info = os.fstat(dest)
            require(output_info.st_uid == os.geteuid() and stat.S_IMODE(output_info.st_mode) == 0o700,
                    "Expected a private output directory.")
            for platform, binaries in platforms.items():
                prefix = f"blue-soc-lite-{platform}-arm64"
                filename = prefix + ".tar.gz"
                flags = os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_RDWR
                fd = os.open(filename, flags, 0o600, dir_fd=dest)
                with os.fdopen(fd, "w+b") as output:
                    created[filename] = os.fstat(fd)
                    result[filename] = archive(output, prefix, {**shared, **binaries}, timestamp)
            require(head() == revision, "HEAD changed during archive creation.")
            return result
        except BaseException:
            # Never remove a pre-existing or replaced file on a failed write.
            for filename, original in created.items():
                current = os.stat(filename, dir_fd=dest, follow_symlinks=False)
                if os.path.samestat(current, original):
                    os.unlink(filename, dir_fd=dest)
            current = os.stat(name, dir_fd=parent, follow_symlinks=False)
            if os.path.samestat(current, os.fstat(dest)):
                os.rmdir(name, dir_fd=parent)
            raise
        finally:
            os.close(dest)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    for flag in ("darwin", "darwin-sha256", "linux", "proof", "name"):
        parser.add_argument("--" + flag, action="append", required=True)
    values = vars(parser.parse_args())
    require(all(len(items) == 1 and items[0] for items in values.values()), "Supply each argument once.")
    opts = {key: items[0] for key, items in values.items()}
    require(re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_-]{0,63}", opts["name"]), "Invalid output name.")
    require(not git("rev-parse", "--show-prefix").strip(), "Run from the repository root.")
    revision = head()
    timestamp = int(git("show", "--no-show-signature", "-s", "--format=%ct", revision))
    require(0 <= timestamp < 8 ** 11, "Commit time does not fit USTAR.")
    hashes = linux_proof(Path(opts["proof"]), revision)
    platforms = {
        "darwin": {"bin/bluesoc": binary(Path(opts["darwin"]), opts["darwin_sha256"], "darwin")},
        "linux": {f"bin/{p}": binary(Path(opts["linux"]) / p, hashes[p], "linux") for p in PRODUCTS},
    }
    shared = materials(revision)
    result = publish(opts["name"], revision, timestamp, shared, platforms)
    print(json.dumps({"result": "PASS", "revision": revision, "unsigned": True, "archives": result},
                     sort_keys=True))


if __name__ == "__main__":
    os.umask(0o077)
    try:
        main()
    except Invalid as error:
        sys.exit(str(error))
    except FileExistsError:
        sys.exit("Output already exists. Choose a new name.")
    except (OSError, ValueError, RecursionError, subprocess.SubprocessError, tarfile.TarError):
        sys.exit("Portable archive creation failed. Check local files, proof format and permissions.")
