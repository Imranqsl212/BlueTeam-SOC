"""Assemble an unsigned offline delivery from independently reviewed kits.

Use a clean macOS or Linux checkout. The trusted inventory covers only the kits.
Review each attachment separately and share the final index digest independently.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import zipfile
import zlib


ROOT = Path(__file__).resolve().parents[2]
sys.path[:0] = [str(ROOT / 'ops' / name) for name in ('rules-kit', 'distribution')]
import portable
import verify_delivery as delivery
from verify_delivery import INDEX, REVISION, require


def head():
    return portable.git('-C', str(ROOT), 'rev-parse', '--verify', 'HEAD^{commit}').strip().decode('ascii')


def checkout():
    require(not portable.git('-C', str(ROOT), 'rev-parse', '--show-prefix').strip(),
            'Run the assembler from its own Git checkout.')
    revision = head()
    require(re.fullmatch('[a-f0-9]{40}', revision), 'Expected a full local Git revision.')
    require(not portable.git('-C', str(ROOT), 'status', '--porcelain', '--untracked-files=all'),
            'Use a clean checkout, including untracked files.')
    script = 'ops/rules-kit/try.sh'
    data = portable.snapshot(ROOT / script)
    require(data == portable.git('-C', str(ROOT), 'cat-file', 'blob', revision + ':' + script),
            'The launcher differs from the current commit.')
    return revision, data


def manifest(hashes):
    return ''.join(f'{hashes[name]}  {name}\n' for name in sorted(hashes)).encode('ascii')


def copy_file(source, target):
    # Keep memory bounded for videos. Hash exactly the bytes copied.
    result = hashlib.sha256()
    with portable.directory(source.parent) as parent:
        before = delivery.file_info(source)
        fd = os.open(source.name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=parent)
        with os.fdopen(fd, 'rb') as stream:
            identity = portable.identity(before)
            require(portable.identity(os.fstat(fd)) == identity, 'Input changed before copying.')
            target.parent.mkdir(parents=True, exist_ok=True)
            with target.open('xb') as output:
                os.fchmod(output.fileno(), 0o700 if before.st_mode & 0o100 else 0o600)
                for chunk in iter(lambda: stream.read(1 << 20), b''):
                    result.update(chunk)
                    output.write(chunk)
            require(portable.identity(os.fstat(fd)) == identity, 'Input changed during copying.')
    return result.hexdigest()


def write_file(path, data):
    with path.open('xb') as output:
        os.fchmod(output.fileno(), 0o600)
        output.write(data)
    return portable.sha(data)


def assemble(kits, trusted, folder, includes=()):
    require(re.fullmatch('[a-fA-F0-9]{64}', trusted), 'Supply the trusted kit inventory SHA-256.')
    paths = delivery.required_paths()
    used = {name.lower() for name in [INDEX, *paths]}
    for name, source in includes:
        delivery.portable(name)
        require(name.lower() not in used, 'Duplicate or reserved attachment name.')
        used.add(name.lower())
        with portable.directory(Path(source).parent):
            delivery.file_info(Path(source))
    inputs = paths - {REVISION, 'try.sh'}
    with portable.directory(kits), portable.directory(folder.parent):
        require(not any(p.samefile(kits) for p in folder.absolute().parents),
                'Choose a destination outside the input kits.')
        delivery.check_tree(kits, inputs)
    revision, launcher = checkout()
    # Exclusive creation leaves existing destinations untouched, including empty ones.
    folder.mkdir(mode=0o700)
    created = folder.lstat()
    try:
        hashes = {name: copy_file(kits / name, folder / name) for name in sorted(inputs)}
        pin = portable.sha(manifest(hashes))
        require(pin == trusted.lower(), 'Kit inventory SHA-256 mismatch.')
        hashes['try.sh'] = write_file(folder / 'try.sh', launcher)
        hashes[REVISION] = write_file(folder / REVISION, (revision + '\n').encode('ascii'))
        for name, source in includes:
            hashes[name] = copy_file(Path(source), folder / name)
        digest = write_file(folder / INDEX, manifest(hashes))
        result = delivery.verify(folder, digest, revision)
        require(head() == revision, 'HEAD changed during assembly.')
        return dict(result, inventory_sha256=pin)
    except BaseException:
        if os.path.samestat(created, folder.lstat()):
            shutil.rmtree(folder)
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument('kits', type=Path, help='reviewed folder containing just the required kits')
    parser.add_argument('trusted_inventory_sha256', help='separately verified kit inventory SHA-256')
    parser.add_argument('new_folder', type=Path, help='new directory outside the kits, under an existing parent')
    parser.add_argument('--include', nargs=2, action='append', default=[], metavar=('RELATIVE_NAME', 'SOURCE'))
    parser.add_argument('--json', action='store_true')
    args = parser.parse_args()
    try:
        result = assemble(args.kits, args.trusted_inventory_sha256, args.new_folder, args.include)
    except (delivery.Invalid, portable.Invalid) as exc:
        result = dict(status='error', error=str(exc))
    except FileExistsError:
        result = dict(status='error', error='Choose a new destination without file or directory conflicts.')
    except (OSError, ValueError, RuntimeError, EOFError, subprocess.SubprocessError,
            tarfile.TarError, zipfile.BadZipFile, zlib.error):
        result = dict(status='error', error='Cannot read the inputs or write and verify a new local delivery.')
    if args.json:
        print(json.dumps(result, sort_keys=True))
    elif 'error' in result:
        print('ERROR  ' + result['error'], file=sys.stderr)
    else:
        print(f"PASS  {result['files']} indexed files, stamped revision {result['revision']}")
        print(f"{result['manifest_sha256']}  {INDEX}")
    return 2 if 'error' in result else 0


if __name__ == '__main__':
    sys.exit(main())
