"""Shared fixed-layout archive checks for Linux service kits."""

from hashlib import sha256
import os
from pathlib import Path
import re
import sys
import tarfile
import zlib

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'ops' / 'agent'))
import archive
from archive import Invalid, require

TARGETS = {'linux-amd64': 62, 'linux-arm64': 183}
KIT = 'v0.2.0-rc.3'


def digest(raw):
    return sha256(raw).hexdigest()


def executable(raw, target):
    require(len(raw) >= 64 and raw[:7] == b'\x7fELF\x02\x01\x01' and
            int.from_bytes(raw[16:18], 'little') in (2, 3) and
            int.from_bytes(raw[18:20], 'little') == TARGETS[target],
            'Expected a Linux executable matching the requested architecture.')


def require_clean_program(raw):
    """Catch common build paths before packaging, including debug data."""
    prefixes = (b'/' + b'users/', b'/private/' + b'tmp/', b'/private/' + b'var/',
                b'/' + b'home/', b'/var/' + b'folders/', os.fsencode(ROOT.as_posix() + '/').lower())
    # Scan the executable in bounded windows. An installer includes both
    # payloads and can be much larger than either program by itself.
    overlap = max(map(len, prefixes)) - 1
    width = 1 << 20
    for offset in range(0, len(raw), width):
        window = raw[max(0, offset - overlap):offset + width].replace(b'\\', b'/').lower()
        require(not any(prefix in window for prefix in prefixes),
                'Rebuild without local paths in Linux programs before packaging.')


def checksums(files, names):
    return ''.join(f'{digest(files[name])}  {name}\n' for name in names[:-1]).encode('ascii')


def unpack(raw, prefix, names, binaries):
    """Read a fixed bounded USTAR layout without following archive paths."""
    decoder = zlib.decompressobj(31)
    data = decoder.decompress(raw, (96 << 20) + 1)
    require(len(data) <= 96 << 20 and decoder.eof and not decoder.unused_data,
            'Expected one complete, bounded gzip stream.')
    files = {}
    offset = 0
    for name in names:
        header = data[offset:offset + tarfile.BLOCKSIZE]
        entry = tarfile.TarInfo.frombuf(header, 'ascii', 'strict')
        require(0 < entry.size <= (64 if name in binaries else 2) << 20, 'Invalid package member size.')
        expected = tarfile.TarInfo(f'{prefix}/{name}')
        expected.size = entry.size
        expected.mode = archive.mode(name)
        require(header == expected.tobuf(tarfile.USTAR_FORMAT), 'Unexpected Linux kit metadata.')
        start = offset + tarfile.BLOCKSIZE
        end = start + entry.size
        offset = (end + 511) // 512 * 512
        require(offset <= len(data) and not any(data[end:offset]), 'Invalid tar member padding.')
        files[name] = data[start:end]
    require(len(data) % tarfile.RECORDSIZE == 0 and 1024 <= len(data) - offset < 1024 + tarfile.RECORDSIZE
            and not any(data[offset:]), 'Unexpected trailing tar data.')
    require(checksums(files, names) == files['SHA256SUMS'], 'Linux kit checksum mismatch.')
    return files


def read_kit(path, expected, product, names, binaries, check):
    match = re.fullmatch(re.escape(product) + r'-(linux-(?:amd64|arm64))\.tar\.gz', path.name)
    require(match and re.fullmatch('[a-f0-9]{64}', expected), 'Supply a Linux kit and its trusted SHA-256.')
    archive.directory(path.absolute().parent)
    try:
        raw = archive.snapshot(path, 64 << 20)
        require(digest(raw) == expected, 'Linux kit SHA-256 mismatch.')
        target = match[1]
        files = unpack(raw, product + '-' + target, names, binaries)
        check(files, target)
        return target, files
    except (TypeError, ValueError, zlib.error, tarfile.TarError, UnicodeError) as exc:
        raise Invalid('Invalid Linux kit.') from exc


def write_kit(destination, product, target, files, read_package):
    prefix = product + '-' + target
    path = destination / (prefix + '.tar.gz')
    sidecar = destination / (path.name + '.sha256')
    created = {}
    try:
        with archive.create(path, created) as output:
            archive.write_archive(output, prefix, files, False)
            output.flush()
            os.fsync(output.fileno())
            archive.verify(output, prefix, files, False)
            output.seek(0)
            checksum = digest(output.read())
        require(read_package(path, checksum) == (target, files), 'Linux kit read-back failed.')
        with archive.create(sidecar, created) as out:
            line = f'{checksum}  {path.name}\n'.encode('ascii')
            out.write(line)
            out.flush()
            os.fsync(out.fileno())
            out.seek(0)
            require(out.read() == line, 'Checksum read-back failed.')
        for file, original in created.items():
            require(os.path.samestat(original, file.lstat()) and file.lstat().st_nlink == 1,
                    'Package changed during verification.')
        return {'kit': KIT, 'archive': path.name, 'sha256': checksum, 'members': len(files), 'unsigned': True}
    except BaseException:
        for file, original in created.items():
            try:
                if os.path.samestat(original, file.lstat()):
                    file.unlink()
            except FileNotFoundError:
                pass
        raise
