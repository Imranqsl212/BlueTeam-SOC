"""Archive one unsigned platform.mjs output without running its programs."""

import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import stat
import sys
import tarfile
import zipfile
import zlib


TARGETS = [f"{system}-{cpu}" for system in ("windows", "linux", "darwin")
           for cpu in ("amd64", "arm64")]
MANIFEST = "SHA256SUMS"
DOCS = {"LICENSE", "NOTICE", "agents.md", "go.LICENSE"}
CHUNK = 1 << 20


class Invalid(Exception):
    pass


def require(condition, message):
    if not condition:
        raise Invalid(message)


def linked(info):
    return stat.S_ISLNK(info.st_mode) or (
        getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT
    )


def directory(path):
    require(not path.drive.startswith("\\\\"), "Use a local path.")
    for parent in reversed(path.parents):
        require(not linked(parent.lstat()), "Directory paths must not follow links.")
    info = path.lstat()
    require(stat.S_ISDIR(info.st_mode) and not linked(info), "Select an existing directory without links.")
    return info


def snapshot(path, limit):
    before = path.lstat()
    require(stat.S_ISREG(before.st_mode) and before.st_nlink == 1 and not linked(before),
            "Only regular files without links are allowed.")
    require(0 < before.st_size <= limit, "Invalid file size.")
    flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0)
    fd = os.open(path, flags | getattr(os, "O_BINARY", 0))
    with os.fdopen(fd, "rb") as source:
        require(os.path.samestat(before, os.fstat(fd)), "Input replaced before reading.")
        data = source.read(before.st_size + 1)
        after = os.fstat(fd)
        require(len(data) == before.st_size == after.st_size and after.st_nlink == 1
                and before.st_mtime_ns == after.st_mtime_ns and os.path.samestat(after, path.lstat()),
                "Input changed while reading.")
        return data


def inputs(source, windows):
    suffix = ".exe" if windows else ""
    names = DOCS | {f"bluesoc-{role}{suffix}" for role in ("agent", "endpoint", "setup")}
    require(set(os.listdir(source)) == names | {MANIFEST}, "Expected exactly the platform.mjs files.")
    # Hash the very same bytes used by both the writer and the read-back check.
    files = {}
    for name in sorted(names):
        limit = 2 if name in DOCS else 160 if name.startswith("bluesoc-setup") else 64
        files[name] = snapshot(source / name, limit << 20)
    expected = "".join(f"{hashlib.sha256(data).hexdigest()}  {name}\n" for name, data in files.items())
    files[MANIFEST] = snapshot(source / MANIFEST, 4096)
    require(files[MANIFEST] == expected.encode("ascii"), "Invalid SHA256SUMS or file digest.")
    require(set(os.listdir(source)) == set(files), "Input directory changed during verification.")
    return files


def mode(name):
    return 0o700 if name.startswith("bluesoc-") else 0o600


def write_archive(output, prefix, files, windows):
    if windows:
        with zipfile.ZipFile(output, "w") as archive:
            for name, data in files.items():
                entry = zipfile.ZipInfo(f"{prefix}/{name}", (1980, 1, 1, 0, 0, 0))
                entry.create_system = 3
                entry.external_attr = (stat.S_IFREG | mode(name)) << 16
                archive.writestr(entry, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=6)
        return
    with gzip.GzipFile(filename="", fileobj=output, mode="wb", mtime=0, compresslevel=6) as gz:
        with tarfile.open(fileobj=gz, mode="w", format=tarfile.USTAR_FORMAT) as archive:
            for name, data in files.items():
                entry = tarfile.TarInfo(f"{prefix}/{name}")
                entry.mode = mode(name)
                entry.size = len(data)
                archive.addfile(entry, io.BytesIO(data))


def compare(reader, data):
    for offset in range(0, len(data), CHUNK):
        require(reader.read(CHUNK) == data[offset:offset + CHUNK], "Archived contents differ.")
    require(not reader.read(1), "Unexpected trailing file bytes.")


def verify(output, prefix, files, windows):
    output.seek(0)
    paths = [f"{prefix}/{name}" for name in files]
    if windows:
        with zipfile.ZipFile(output, "r") as archive:
            require(archive.namelist() == paths, "Unexpected ZIP members.")
            for item, (name, data) in zip(archive.infolist(), files.items()):
                require(item.file_size == len(data)
                        and (item.external_attr >> 16) == (stat.S_IFREG | mode(name)),
                        "Wrong ZIP size or permissions.")
                with archive.open(item) as reader:
                    compare(reader, data)
        return
    with gzip.GzipFile(fileobj=output, mode="rb") as gz:
        with tarfile.open(fileobj=gz, mode="r:") as archive:
            for path, (name, data) in zip(paths, files.items()):
                item = archive.next()
                require(item and item.type == tarfile.REGTYPE and item.name == path
                        and item.size == len(data) and item.mode == mode(name), "Unexpected tar member.")
                with archive.extractfile(item) as reader:
                    compare(reader, data)
            require(archive.next() is None, "Extra tar member.")
        # Read through the gzip trailer to check its CRC and the final tar padding.
        padding = gz.read(tarfile.RECORDSIZE + 1)
        require(len(padding) <= tarfile.RECORDSIZE and not any(padding), "Invalid tar padding.")


def create(path, created):
    stream = open(path, "x+b", opener=lambda name, flags: os.open(name, flags, 0o600))
    created[path] = os.fstat(stream.fileno())
    return stream


def build(target, source, dest):
    require(target in TARGETS, "Unsupported target.")
    src, dst = directory(source), directory(dest)
    require(not os.path.samestat(src, dst), "Use separate input and output directories.")
    windows = target.startswith("windows-")
    prefix = "blue-soc-agent-" + target
    path = dest / (prefix + (".zip" if windows else ".tar.gz"))
    checksum = path.with_name(path.name + ".sha256")
    files = inputs(source, windows)
    require(os.path.samestat(src, directory(source)) and os.path.samestat(dst, directory(dest)),
            "Directory changed during verification.")
    created = {}
    try:
        with create(path, created) as output:
            write_archive(output, prefix, files, windows)
            output.flush()
            os.fsync(output.fileno())
            verify(output, prefix, files, windows)
            output.seek(0)
            digest = hashlib.file_digest(output, "sha256").hexdigest()
        with create(checksum, created) as sidecar:
            line = f"{digest}  {path.name}\n".encode("ascii")
            sidecar.write(line)
            sidecar.flush()
            os.fsync(sidecar.fileno())
            sidecar.seek(0)
            require(sidecar.read() == line, "Checksum read-back failed.")
        for output_path, original in created.items():
            current = output_path.lstat()
            require(os.path.samestat(original, current) and current.st_nlink == 1 and not linked(current),
                    "Output replaced during verification.")
        return {"archive": path.name, "sha256": digest, "unsigned": True, "members": len(files)}
    except BaseException:
        for output_path, original in created.items():
            try:
                if os.path.samestat(original, output_path.lstat()):
                    output_path.unlink()
            except FileNotFoundError:
                pass
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("target", choices=TARGETS)
    parser.add_argument("input_dir", type=Path)
    parser.add_argument("existing_output_dir", type=Path)
    args = parser.parse_args()
    print(json.dumps(build(args.target, args.input_dir, args.existing_output_dir), sort_keys=True))


if __name__ == "__main__":
    try:
        main()
    except Invalid as error:
        sys.exit(str(error))
    except FileExistsError:
        sys.exit("Archive or checksum already exists. Choose a fresh destination.")
    except (OSError, EOFError, ValueError, tarfile.TarError, zipfile.BadZipFile, zlib.error):
        sys.exit("Archive creation failed. Check the inputs, destination and permissions.")
