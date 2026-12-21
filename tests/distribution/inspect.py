"""Check portable archives in memory without extracting or executing programs.

python3 -I -B tests/distribution/inspect.py ARCHIVE.tar.gz [ARCHIVE.tar.gz ...]
Manifest hashes show consistency only. Compare the reported archive digest and
revision with separately trusted values before using these executables.
"""

from hashlib import sha256
import json
import os
import re
import stat
import struct
import sys
import tarfile
import zlib


MAX_COMPRESSED = 96 << 20
MAX_EXPANDED = 160 << 20
GUIDES = {"RUN.md", "RUN.ru.md", "LICENSE", "NOTICE", "SOURCE_REVISION", "SHA256SUMS"}
ATTRIBUTION = {
    "third_party/" + name + ".LICENSE"
    for name in ("go", "go-sqlite3", "lib-pq", "lucide-react", "react", "react-dom", "scheduler", "yaml")
} | {"third_party/yaml.NOTICE"}
PROGRAMS = {
    "darwin-arm64": {"bin/bluesoc"},
    "linux-arm64": {"bin/bluesoc", "bin/bluesoc-agent", "bin/bluesoc-endpoint"},
}
ROOTS = {"blue-soc-lite-" + target: target for target in PROGRAMS}
PRIVATE = re.compile(
    rb"/(?:Users|home|var/folders|private/tmp)/|[A-Za-z]:[\\/]+Users[\\/]+"
    rb"|-----(?:BEGIN|END) [A-Z0-9][A-Z0-9 -]{0,63}-----"
)


class Rejected(Exception):
    """Only constant reason codes may be shown in a report."""


def require(ok, code):
    if not ok:
        raise Rejected(code)


def read_gzip(path):
    original = os.lstat(path)
    require(stat.S_ISREG(original.st_mode) and 18 <= original.st_size <= MAX_COMPRESSED, "invalid_input")
    digest = sha256()
    decoder = zlib.decompressobj(16 + zlib.MAX_WBITS)
    data = bytearray()
    size = 0
    fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW)
    with os.fdopen(fd, "rb") as stream:
        require(os.path.samestat(original, os.fstat(fd)), "input_changed")
        while chunk := stream.read(65536):
            if size == 0:
                # No optional gzip data, original name or timestamp.
                require(chunk[:8] == b"\x1f\x8b\x08\x00\x00\x00\x00\x00", "gzip_header")
            size += len(chunk)
            require(size <= original.st_size, "input_changed")
            digest.update(chunk)
            data.extend(decoder.decompress(chunk, MAX_EXPANDED + 1 - len(data)))
            require(len(data) <= MAX_EXPANDED and not decoder.unconsumed_tail, "expansion_limit")
            require(not decoder.unused_data, "trailing_gzip_data")
        after = os.fstat(fd)
        require(size == original.st_size == after.st_size and original.st_mtime_ns == after.st_mtime_ns,
                "input_changed")
    require(decoder.eof, "truncated_gzip")
    return data, digest.hexdigest()


def check_elf(data):
    require(len(data) >= 64 and data[:7] == b"\x7fELF\x02\x01\x01" and data[7] in (0, 3), "elf_ident")
    kind, machine, version, entry, phoff = struct.unpack_from("<HHIQQ", data, 16)
    hsize, stride, count = struct.unpack_from("<HHH", data, 52)
    require(kind in (2, 3) and machine == 183 and version == 1 and entry, "elf_architecture")
    require(hsize == 64 and stride == 56 and 0 < count <= 4096
            and 64 <= phoff <= len(data) - count * stride, "elf_program_headers")
    for n in range(count):
        p_type, flags, offset, addr, _, size, memory, _ = struct.unpack_from(
            "<IIQQQQQQ", data, phoff + n * stride)
        if p_type == 1 and flags & 1 and addr <= entry < addr + size:
            require(size <= memory and offset + size <= len(data), "elf_segment")
            return
    raise Rejected("elf_entry")


def check_macho(data):
    require(len(data) >= 32, "mach_header")
    magic, cpu, _, kind, count, size = struct.unpack_from("<6I", data)
    require(magic == 0xFEEDFACF and cpu == 0x0100000C and kind == 2, "mach_architecture")
    end = 32 + size
    require(0 < count <= 4096 and end <= len(data), "mach_load_commands")
    off = 32
    executable = entry = False
    for _ in range(count):
        require(off + 8 <= end, "mach_command_header")
        cmd, length = struct.unpack_from("<II", data, off)
        require(length >= 8 and not length % 8 and off + length <= end, "mach_command_size")
        if cmd == 0x19:  # LC_SEGMENT_64
            require(length >= 72, "mach_segment")
            start, length_on_disk, _, prot = struct.unpack_from("<QQII", data, off + 40)
            require(start + length_on_disk <= len(data), "mach_segment_bounds")
            executable |= bool(length_on_disk and prot & 4)
        elif cmd == 0x80000028:  # LC_MAIN
            require(length == 24 and struct.unpack_from("<Q", data, off + 8)[0] < len(data), "mach_entry")
            entry = True
        elif cmd == 5 and length >= 16:  # LC_UNIXTHREAD
            entry = True
        off += length
    require(off == end and executable and entry, "mach_executable")


def check_manifest(text, hashes):
    sums = {}
    require(text.endswith("\n"), "incomplete_manifest")
    for line in text[:-1].split("\n"):
        match = re.fullmatch(r"([0-9a-f]{64})  ([A-Za-z0-9._/-]+)", line)
        require(match is not None and match[2] not in sums, "invalid_manifest_line")
        sums[match[2]] = match[1]
    require(sums == hashes, "manifest_mismatch")


def inspect_archive(path):
    raw, digest = read_gzip(path)
    require(len(raw) % 512 == 0, "tar_alignment")
    cursor = 0
    target = revision = manifest = None
    hashes, seen = {}, set()
    workspace = os.fsencode(os.getcwd())
    while cursor + 512 <= len(raw):
        header = bytes(raw[cursor:cursor + 512])
        if not any(header):
            break
        # Read only raw USTAR records. Reject extension headers before they
        # can change member paths, apply metadata or expand sparse files.
        require(header[257:265] == tarfile.POSIX_MAGIC and not any(header[345:])
                and not any(header[157:257]), "unsupported_tar_header")
        item = tarfile.TarInfo.frombuf(header, "ascii", "strict")
        require(item.type in (tarfile.REGTYPE, tarfile.AREGTYPE)
                and header[:100] == item.name.encode("ascii").ljust(100, b"\x00"), "non_regular_member")
        require(item.uid == item.gid == 0 and not any(header[265:329]), "personal_ownership")
        root, _, name = item.name.partition("/")
        require(root in ROOTS and (target is None or ROOTS[root] == target), "invalid_root")
        target = ROOTS[root]
        binary = name in PROGRAMS[target]
        require((binary or name in GUIDES or name in ATTRIBUTION) and name not in seen,
                "unexpected_or_duplicate_member")
        seen.add(name)
        require(item.mode == (0o755 if binary else 0o644), "member_permissions")
        require(0 < item.size <= ((96 if binary else 2) << 20), "member_size")
        start = cursor + 512
        end = start + item.size
        cursor = (end + 511) // 512 * 512
        require(cursor <= len(raw) and not any(raw[end:cursor]), "truncated_or_padded_member")
        data = memoryview(raw)[start:end]
        require(not PRIVATE.search(data) and (len(workspace) < 5 or raw.find(workspace, start, end) < 0),
                "private_material")
        if name != "SHA256SUMS":
            hashes[name] = sha256(data).hexdigest()
        if binary:
            (check_elf if target == "linux-arm64" else check_macho)(data)
        else:
            text = bytes(data).decode("utf-8")
            require("\x00" not in text and text.strip(), "invalid_text")
            if name == "SOURCE_REVISION":
                require(re.fullmatch(r"(?:[a-f0-9]{40}|[a-f0-9]{64})\n", text)
                        and text[:-1].strip("0"), "invalid_revision")
                revision = text[:-1]
            elif name == "SHA256SUMS":
                manifest = text
    require(len(raw) - cursor >= 1024 and not any(memoryview(raw)[cursor:]), "missing_or_invalid_tar_end")
    require(target and seen == PROGRAMS[target] | GUIDES | ATTRIBUTION, "missing_members")
    check_manifest(manifest, hashes)
    return {"result": "PASS", "target": target, "revision": revision, "sha256": digest,
            "members": len(seen), "binary_sha256": {
                name.split("/")[1]: hashes[name] for name in sorted(PROGRAMS[target])}}


def main(paths):
    if not paths:
        print(json.dumps({"result": "BLOCKED", "reason": "provide_one_or_more_archives"}))
        return 2
    reports = []
    for index, path in enumerate(paths, 1):
        try:
            report = inspect_archive(path)
        except Rejected as error:
            report = {"result": "FAIL", "reason": str(error)}
        except (OSError, ValueError, tarfile.TarError, struct.error, zlib.error):
            report = {"result": "FAIL", "reason": "unreadable_or_malformed_archive"}
        reports.append({"index": index, **report})
    ok = all(report["result"] == "PASS" for report in reports)
    print(json.dumps({"result": "PASS" if ok else "FAIL", "archives": reports}, separators=(",", ":")))
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
