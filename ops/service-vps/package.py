"""Build a local Linux site kit from one independently verified Lite CLI."""

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'ops' / 'service-input'))
from linux_kit import (KIT, TARGETS, Invalid, archive, checksums, digest, executable, read_kit,
                       require, require_clean_program, write_kit)

PRODUCT = 'blue-soc-vps'
PANEL = 'bluesoc-lite'
MANAGER = 'bluesoc-vps'
LICENSES = ('go', 'go-sqlite3', 'lib-pq', 'lucide-react', 'react', 'react-dom', 'scheduler', 'yaml')
ASSETS = {
    'README.md': 'docs/service-vps.md',
    'README.ru.md': 'docs/service-vps.ru.md',
    'blue-soc-vps.service': 'ops/service-vps/blue-soc-vps.service',
    'LICENSE': 'LICENSE', 'NOTICE': 'NOTICE',
    'third_party/yaml.NOTICE': 'third_party/yaml.NOTICE',
    **{f'third_party/{name}.LICENSE': f'third_party/{name}.LICENSE' for name in LICENSES},
}
LEGACY_NAMES = [*sorted([*ASSETS, 'manifest.json', PANEL, MANAGER]), 'SHA256SUMS']
ASSETS.update({
    'one-site.sh': 'ops/service-vps/one-site.sh',
    'ONE-SITE.md': 'docs/one-site.md',
    'ONE-SITE.ru.md': 'docs/one-site.ru.md',
})
NAMES = [*sorted([*ASSETS, 'manifest.json', PANEL, MANAGER]), 'SHA256SUMS']


def validate_program(data, target, role):
    executable(data, target)
    # ELF64 little-endian program headers. A PT_INTERP would depend on
    # a separate, possibly absent runtime loader in the guest.
    start = int.from_bytes(data[32:40], 'little')
    size = int.from_bytes(data[54:56], 'little')
    count = int.from_bytes(data[56:58], 'little')
    require(start >= 64 and size == 56 and 0 < count <= 512 and start + size * count <= len(data),
            'Expected complete ELF64 program headers.')
    kinds = {int.from_bytes(data[i:i + 4], 'little') for i in range(start, start + count*size, size)}
    require(1 in kinds and 3 not in kinds, 'Provide a static Linux binary without a runtime loader.')
    marker = b'bluesoc/internal/app' if role == PANEL else b'bluesoc/ops/service-vps'
    require(marker in data, 'Unexpected application in the site kit.')
    if role == PANEL:
        require(all(part in data for part in (b'CGO_ENABLED=1', b'service-inputs', b'web/dist', b'fleet-listen')),
                'Expected an SQLite-enabled service CLI with the embedded UI and local Fleet support.')


def build_manager(target):
    env = dict(os.environ, GOOS='linux', GOARCH=target.split('-')[1], GOPROXY='off', GOSUMDB='off',
               GOVCS='*:off', GOWORK='off', GOFLAGS='', GOTOOLCHAIN='local', CGO_ENABLED='0')
    with tempfile.TemporaryDirectory(prefix='site-manager-') as tmp:
        path = Path(tmp) / MANAGER
        subprocess.run(['go', 'build', '-p', '1', '-trimpath', '-buildvcs=false', '-mod=readonly',
                        '-ldflags=-s -w', '-o', path, './ops/service-vps'],
                       env=env, cwd=ROOT, timeout=180, check=True)
        return archive.snapshot(path, 64 << 20)


def manifest(files, target):
    values = {
        'kit': KIT, 'target': target, 'unsigned': True, 'profile': 'lite',
        'management_address': '127.0.0.1', 'workspace': 'svc-site',
        'automatic_start': False, 'fleet_listener': False, 'collector': False,
        'local_agent_opt_in': {'address': '127.0.0.1', 'workspace': 'fleet-site', 'paired_backup': True},
        'program_sha256': {name: digest(files[name]) for name in (PANEL, MANAGER)},
    }
    return (json.dumps(values, indent=2, sort_keys=True) + '\n').encode('ascii')


def check(files, target):
    for role in (PANEL, MANAGER):
        validate_program(files[role], target, role)
    require(files['manifest.json'] == manifest(files, target), 'Linux site manifest mismatch.')


def read_package(path, expected):
    # Earlier kits have exactly the same program contract but no one-site
    # installer. Accept either complete, checksum-bound layout, never a mix.
    try:
        return read_kit(path, expected, PRODUCT, NAMES, (PANEL, MANAGER), check)
    except Invalid as current:
        try:
            return read_kit(path, expected, PRODUCT, LEGACY_NAMES, (PANEL, MANAGER), check)
        except Invalid:
            raise current from None


def build(target, panel, expected, destination):
    require(target in TARGETS, 'Select a supported Linux target.')
    archive.directory(panel.parent)
    out = archive.directory(destination)
    data = archive.snapshot(panel, 64 << 20)
    require(digest(data) == expected, 'Supplied Lite digest mismatch.')
    validate_program(data, target, PANEL)
    require_clean_program(data)
    # The new manager must not offer a connector unsupported by its CLI.
    # This is a build-time compatibility check, not a substitute for the
    # real loopback exercise or a change to earlier archive manifests.
    require(b'confirm_local_check' in data and b'local-readiness-v1' in data,
            'Use a Lite build with confirmed local application checks.')
    require(b'Usage: bluesoc check-pair -nginx' in data and b'bluesoc/internal/serviceinput.ReviewPair' in data,
            'Use a Lite build with the offline check-pair command.')
    require(b'Usage: bluesoc prepare-export -format docker|cloudtrail|cloudflare' in data and
            b'bluesoc/internal/serviceinput.PrepareExport' in data,
            'Use a Lite build with offline preparation for all three export formats.')
    files = {PANEL: data, MANAGER: build_manager(target)}
    validate_program(files[MANAGER], target, MANAGER)
    require_clean_program(files[MANAGER])
    for name, path in ASSETS.items():
        content = archive.snapshot(ROOT / path, 2 << 20)
        if name.startswith('ONE-SITE'):
            content, marker, _ = content.partition(b'<!-- manual-profile -->')
            require(marker, 'Missing separation between managed and manual site setup.')
            content = content.replace(b'(one-site.', b'(ONE-SITE.')
        if name == 'README.md':
            content = b'[Install one website with systemd](ONE-SITE.md)\n\n' + content
        if name == 'README.ru.md':
            content = '[Установка одного сайта с systemd](ONE-SITE.ru.md)\n\n'.encode() + content
        if name.endswith('.md'):
            content = content.replace(b'(service-vps.md)', b'(README.md)')
            content = content.replace(b'(service-vps.ru.md)', b'(README.ru.md)')
        files[name] = content
    files['manifest.json'] = manifest(files, target)
    files['SHA256SUMS'] = checksums(files, NAMES)
    require(os.path.samestat(out, archive.directory(destination)), 'Output directory changed.')
    return write_kit(destination, PRODUCT, target, {name: files[name] for name in NAMES}, read_package)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    commands = parser.add_subparsers(dest='command', required=True)
    create = commands.add_parser('build')
    create.add_argument('target', choices=TARGETS)
    create.add_argument('panel', type=Path)
    create.add_argument('sha256')
    create.add_argument('destination', type=Path)
    verify = commands.add_parser('verify')
    verify.add_argument('archive', type=Path)
    verify.add_argument('sha256')
    args = parser.parse_args()
    if args.command == 'build':
        result = build(args.target, args.panel.absolute(), args.sha256, args.destination.absolute())
    else:
        target, files = read_package(args.archive, args.sha256)
        result = json.loads(files['manifest.json'])
        result.update(sha256=args.sha256, members=len(files))
    print(json.dumps(result, sort_keys=True))


if __name__ == '__main__':
    try:
        main()
    except (Invalid, OSError, subprocess.SubprocessError) as error:
        sys.exit(str(error))
