"""Package a reviewed Linux platform.mjs build. Never run the bundled tools."""

import argparse
import json
import os
from pathlib import Path
import re
import sys

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'ops' / 'service-input'))
from linux_kit import (KIT, TARGETS, Invalid, archive, checksums, digest, executable, read_kit,
                       require, require_clean_program, write_kit)

PRODUCT = 'blue-soc-node'
ROLES = ('bluesoc-agent', 'bluesoc-endpoint')
SETUP = 'bluesoc-setup'
ASSETS = {
    'README.md': 'docs/service-input-agent.md',
    'README.ru.md': 'docs/service-input-agent.ru.md',
    'FLEET.md': 'docs/service-input-fleet.md',
    'FLEET.ru.md': 'docs/service-input-fleet.ru.md',
    'bluesoc-service': 'ops/service-input/bluesoc-service',
    'agent.service': 'ops/service-input/agent.service',
    'LICENSE': 'LICENSE',
    'NOTICE': 'NOTICE',
    'go.LICENSE': 'third_party/go.LICENSE',
}
NAMES = [*sorted([*ASSETS, 'manifest.json', SETUP]), 'SHA256SUMS']


def manifest(target, hashes):
    values = {
        'kit': KIT, 'target': target, 'unsigned': True, 'service_profiles': ['minimal', 'custom'],
        'custom_export_required': True,
        'automatic_collection_on_install': False, 'fleet_version': '0.2.0',
        'endpoint_record_schema': 1, 'embedded_sha256': hashes,
    }
    return (json.dumps(values, indent=2, sort_keys=True) + '\n').encode('ascii')


def members(target, source):
    require(target in TARGETS, 'Expected a supported Linux target.')
    inputs = archive.inputs(source, windows=False)
    setup = inputs[SETUP]
    executable(setup, target)
    require(b'bluesoc/cmd/bluesoc-setup' in setup, 'Expected the Blue SOC setup executable.')
    hashes = {}
    for name in ROLES:
        payload = inputs[name]
        executable(payload, target)
        require_clean_program(payload)
        hashes[name] = digest(payload)
        require(payload in setup and hashes[name].encode('ascii') in setup,
                'Setup does not contain the expected payload and digest.')
    require_clean_program(setup)
    require(b'bluesoc/cmd/bluesoc-agent' in inputs[ROLES[0]] and
            b'--process-scope' in inputs[ROLES[1]] and
            b'bluesoc/cmd/bluesoc-agent' not in inputs[ROLES[1]],
            'Expected the matched Go agent and Rust endpoint.')
    files = {name: archive.snapshot(ROOT / rel, 2 << 20) for name, rel in ASSETS.items()}
    docs = {Path(path).name: name for name, path in ASSETS.items() if name.endswith('.md')}
    for name in docs.values():
        for source_name, kit_name in docs.items():
            files[name] = files[name].replace(f'({source_name})'.encode(), f'({kit_name})'.encode())
    files[SETUP] = setup
    files['manifest.json'] = manifest(target, hashes)
    files['SHA256SUMS'] = checksums(files, NAMES)
    return {name: files[name] for name in NAMES}


def check(files, target):
    executable(files[SETUP], target)
    info = json.loads(files['manifest.json'])
    hashes = info.get('embedded_sha256') if isinstance(info, dict) else None
    require(isinstance(hashes, dict) and sorted(hashes) == list(ROLES) and
            len(set(hashes.values())) == 2 and files['manifest.json'] == manifest(target, hashes),
            'Invalid Linux kit manifest.')
    for value in hashes.values():
        require(isinstance(value, str) and re.fullmatch('[a-f0-9]{64}', value)
                and value.encode('ascii') in files[SETUP], 'Unknown embedded payload.')


def read_package(path, expected):
    return read_kit(path, expected, PRODUCT, NAMES, (SETUP,), check)


def build(target, source, destination):
    src, dst = archive.directory(source), archive.directory(destination)
    require(not os.path.samestat(src, dst), 'Use separate build and output directories.')
    files = members(target, source)
    require(os.path.samestat(src, archive.directory(source)) and
            os.path.samestat(dst, archive.directory(destination)), 'A selected directory changed.')
    return write_kit(destination, PRODUCT, target, files, read_package)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    commands = parser.add_subparsers(dest='command', required=True)
    create = commands.add_parser('build')
    create.add_argument('target', choices=TARGETS)
    create.add_argument('source', type=Path)
    create.add_argument('destination', type=Path)
    verify = commands.add_parser('verify')
    verify.add_argument('path', type=Path)
    verify.add_argument('sha256')
    args = parser.parse_args()
    if args.command == 'build':
        result = build(args.target, args.source.absolute(), args.destination.absolute())
    else:
        target, files = read_package(args.path, args.sha256)
        result = {'kit': KIT, 'target': target, 'members': len(files), 'sha256': args.sha256, 'unsigned': True}
    print(json.dumps(result, sort_keys=True))


if __name__ == '__main__':
    try:
        main()
    except (Invalid, OSError) as error:
        sys.exit(str(error))
