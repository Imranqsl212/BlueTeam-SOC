"""Check a complete offline delivery against a separately trusted index digest.

Read the finished folder in place. No products are executed or unpacked to disk.
Revision checks cover stamped artifacts only and cannot establish provenance.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import sys
import tarfile
import zipfile
import zlib


INDEX = 'SHA256SUMS'
MAX_INDEX_BYTES = 2 << 20
REVISION = 'SOURCE_REVISION'
POSIX = ('darwin-arm64', 'darwin-amd64', 'linux-arm64', 'linux-amd64')
RULES = 'rules/blue-soc-rules-examples.tar.gz'
WINDOWS = 'lite/windows-amd64/blue-soc-lite-windows-amd64.zip'
PAIRS = [RULES] + [
    f'{folder}/blue-soc-{product}-linux-{cpu}.tar.gz'
    for folder, product in (('linux-kits', 'vps'), ('agents', 'node'), ('agents', 'agent'))
    for cpu in ('arm64', 'amd64')
]
KITS = {
    'inbox': ('blue-inbox-linux-amd64', 'blue-inbox-linux-arm64', 'blue-inbox.service',
              'README.md', 'README.ru.md', 'LICENSE', 'NOTICE', 'go.LICENSE'),
    'lite/windows-amd64': (Path(WINDOWS).name, 'install-windows.ps1', 'one-command.txt'),
}
for target in POSIX:
    KITS['lite/' + target] = (f'blue-soc-lite-{target}.tar.gz', REVISION, 'install.sh', 'one-command.txt')


class Invalid(ValueError):
    pass


def require(condition, message):
    if not condition:
        raise Invalid(message)


def portable(name):
    for part in name.split('/'):
        require(re.fullmatch(r'[a-zA-Z0-9_.-]{1,255}', part) and not part.endswith('.') and
                not re.fullmatch(r'CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9]', part.split('.')[0].upper()),
                'Expected portable relative paths with simple ASCII names.')


def parse_index(raw):
    entries = {}
    seen = {INDEX.lower()}
    require(raw.endswith(b'\n'), 'Expected a checksum list with a final newline.')
    for row in raw[:-1].decode('ascii').split('\n'):
        match = re.fullmatch(r'([0-9a-f]{64})  (.+)', row)
        require(match, 'Expected a lowercase SHA-256, two spaces and a relative path.')
        digest, name = match.groups()
        portable(name)
        require(name.lower() not in seen, 'Duplicate or conflicting checksum entry.')
        seen.add(name.lower())
        entries[name] = digest
    return entries


def file_info(path, directory=False):
    info = path.lstat()
    regular = stat.S_ISREG(info.st_mode) and info.st_nlink == 1
    require(not getattr(info, 'st_file_attributes', 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT and
            (stat.S_ISDIR(info.st_mode) if directory else regular),
            'Expected ordinary files and directories without links.')
    return info


def control(path):
    require(file_info(path).st_size <= MAX_INDEX_BYTES, 'Oversized index or control file.')
    return path.read_bytes()


def digest(stream):
    result = hashlib.sha256()
    for chunk in iter(lambda: stream.read(1 << 20), b''):
        result.update(chunk)
    return result.hexdigest()


def required_paths():
    required = {REVISION, 'try.sh', *PAIRS, *(name + '.sha256' for name in PAIRS)}
    for folder, names in KITS.items():
        required.update(folder + '/' + name for name in (*names, INDEX))
    return required


def check_tree(root, paths):
    # Match every level before descending. Extra empty folders and collisions
    # between differently cased parent names would otherwise be easy to miss.
    children = {}
    for name in paths:
        parent = ''
        for part in name.split('/'):
            children.setdefault(parent, set()).add(part)
            parent = parent + '/' + part if parent else part
    for parent, names in children.items():
        folder = root / parent
        file_info(folder, directory=True)
        require(len(set(map(str.lower, names))) == len(names), 'Conflicting directory or file names.')
        require(set(os.listdir(folder)) == names, 'Missing or unlisted files or directories.')


def inventory(root, entries):
    check_tree(root, [INDEX, *entries])
    for name, expected in entries.items():
        path = root / name
        file_info(path)
        with path.open('rb') as stream:
            require(digest(stream) == expected, 'Checksum mismatch for ' + name)


def members(path):
    if path.suffix == '.zip':
        with zipfile.ZipFile(path) as archive:
            for item in archive.infolist():
                require(not item.is_dir() and stat.S_IFMT(item.external_attr >> 16) in (0, stat.S_IFREG),
                        'Expected regular ZIP members.')
                with archive.open(item) as stream:
                    yield item.filename, item.file_size, stream
    else:
        with tarfile.open(path, 'r|gz') as archive:
            for item in archive:
                require(item.isfile(), 'Expected regular tar members.')
                if item.name == 'bin/bluesoc':
                    require(item.mode & 0o100, 'Lite command lacks execute permission.')
                with archive.extractfile(item) as stream:
                    yield item.name, item.size, stream


def verify_archive(path, revision_hash, prefix, required):
    hashes = {}
    index = None
    seen = set()
    for name, size, stream in members(path):
        require(name.startswith(prefix) and size > 0, 'Unexpected archive layout in ' + path.name)
        name = name[len(prefix):]
        portable(name)
        require(name.lower() not in seen, 'Duplicate archive member in ' + path.name)
        seen.add(name.lower())
        if name == INDEX:
            require(size <= MAX_INDEX_BYTES, 'Oversized archive index.')
            index = parse_index(stream.read())
        else:
            hashes[name] = digest(stream)
    require(hashes.get(REVISION) == revision_hash, 'Revision mismatch in ' + path.name)
    require(required <= hashes.keys(), 'Incomplete archive ' + path.name)
    # The flat Lite tarballs have no internal checksum list.
    if prefix or index is not None:
        require(hashes == index, 'Internal checksum mismatch in ' + path.name)


def verify(root, trusted, revision=None):
    require(re.fullmatch('[0-9a-fA-F]{64}', trusted), 'Supply the trusted SHA-256 of SHA256SUMS.')
    require(not root.drive.startswith('\\\\'), 'Choose a local delivery folder.')
    file_info(root, directory=True)
    raw = control(root / INDEX)
    require(hashlib.sha256(raw).hexdigest() == trusted.lower(), 'Root index SHA-256 mismatch.')
    entries = parse_index(raw)
    required = required_paths()
    require(required <= entries.keys(), 'Missing required delivery files.')
    empty = hashlib.sha256(b'').hexdigest()
    require(all(entries[name] != empty for name in required), 'Empty required delivery file.')
    inventory(root, entries)

    stamp = control(root / REVISION)
    require(re.fullmatch(rb'[0-9a-f]{40}\n', stamp), 'Invalid SOURCE_REVISION.')
    actual = stamp[:-1].decode('ascii')
    require(revision is None or actual == revision.lower(), 'Unexpected source revision.')
    for folder, names in KITS.items():
        index = parse_index(control(root / folder / INDEX))
        require(index == {name: entries[folder + '/' + name] for name in names},
                'Kit checksum mismatch in ' + folder)
    for name in PAIRS:
        expected = f'{entries[name]}  {Path(name).name}\n'.encode('ascii')
        require(control(root / (name + '.sha256')) == expected, 'Sidecar mismatch for ' + name)
    for target in POSIX:
        folder = 'lite/' + target
        require(entries[folder + '/' + REVISION] == entries[REVISION], 'Revision mismatch in ' + folder)
        verify_archive(root / folder / f'blue-soc-lite-{target}.tar.gz', entries[REVISION], '', {'bin/bluesoc'})
    verify_archive(root / WINDOWS, entries[REVISION], 'app/', {'bluesoc.exe'})
    verify_archive(root / RULES, entries[REVISION], 'blue-soc-rules-examples/',
                   {'suites/checkout.yaml', 'suites/third-export.yaml'})
    return dict(status='pass', revision=actual, files=len(entries), manifest_sha256=trusted.lower())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('folder', type=Path)
    parser.add_argument('trusted_sha256', help='separately obtained SHA-256 of the root SHA256SUMS')
    parser.add_argument('--revision', help='expected full source revision')
    parser.add_argument('--json', action='store_true')
    args = parser.parse_args()
    try:
        result = verify(args.folder, args.trusted_sha256, args.revision)
    except Invalid as exc:
        result = dict(status='error', error=str(exc))
    except (OSError, ValueError, RuntimeError, EOFError, tarfile.TarError, zipfile.BadZipFile, zlib.error):
        result = dict(status='error', error='Cannot read the complete delivery, index or archive.')
    if args.json:
        print(json.dumps(result, sort_keys=True))
    elif 'error' in result:
        print('ERROR  ' + result['error'], file=sys.stderr)
    else:
        print(f"PASS  {result['files']} indexed files, stamped revision {result['revision']}")
    return 2 if 'error' in result else 0


if __name__ == '__main__':
    sys.exit(main())
