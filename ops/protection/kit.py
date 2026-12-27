"""Package the exact four programs from an isolated Apple Silicon lab run."""

import argparse
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'ops' / 'distribution'))
import portable as pkg

PREFIX = 'blue-soc-protection-lab-darwin-arm64'
PARTS = {
    'panel': 'bluesoc',
    'gateway': 'blue-lab-gateway',
    'nginx': 'nginx',
    'collector': 'bluesoc-endpoint',
}
RUNTIME = ['applications', 'check', 'lab', 'postgres', 'processes', 'receiver', 'runtime']
GUIDES = {
    'README.md': 'docs/protection-lab.md',
    'README.ru.md': 'docs/protection-lab.ru.md',
    'bin/blue-lab': 'ops/protection/blue-lab',
    'ops/service-input/linux-guest.mjs': 'ops/service-input/linux-guest.mjs',
    **{f'ops/protection/{item}.mjs': f'ops/protection/{item}.mjs' for item in RUNTIME},
}

def proof(raw, revision):
    pkg.require(len(raw) <= 512 << 10, 'Use the JSON produced by the standalone verifier.')
    obj = json.loads(raw, object_pairs_hook=pkg.unique_object, parse_constant=pkg.invalid_number)
    expected = {'sha': revision, 'clean': True}
    pkg.require(isinstance(obj, dict) and obj.get('profile') == 'service-acceptance-v1'
                and obj.get('status') == 'PASS' and obj.get('cleaned') is True and not obj.get('failures')
                and obj.get('system') == ['darwin', 'arm64']
                and type(obj.get('seconds')) is int and obj['seconds'] in (35, 600)
                and obj.get('source') == {'start': expected, 'end': expected},
                'Use one passing clean-checkout run on the current Apple Silicon revision.')
    checks = obj.get('checks')
    ids = {f'A{n:02d}' for n in range(1, 13)}
    pkg.require(isinstance(checks, dict) and set(checks) == ids and all(
        isinstance(checks[k], dict) and checks[k].get('status') == 'PASS' for k in ids
    ), 'A01 through A12 must pass in a single lab.')
    pkg.require(checks['A08'].get('seconds') == obj['seconds'] and checks['A08'].get('manual') is True
                and checks['A08'].get('panelStopped') is True and checks['A08'].get('mode') == 'observe'
                and type(checks['A08'].get('activationCount')) is int and checks['A08']['activationCount'] == 1,
                'Check independent expiry and manual rollback first.')
    digests = obj.get('sha256')
    pkg.require(isinstance(digests, dict) and set(digests) == set(PARTS)
                and all(isinstance(d, str) and re.fullmatch('[a-f0-9]{64}', d) for d in digests.values()),
                'Expected four measured executable digests.')
    return obj['seconds'], digests

def committed(revision, name):
    data = pkg.git('show', '--no-ext-diff', '--no-textconv', f'{revision}:{name}')
    pkg.require(0 < len(data) <= 2 << 20 and b'\0' not in data and data.decode('utf-8').strip(),
                'Unexpected committed text file.')
    return data

def nginx_license(revision, folder):
    source = committed(revision, 'ops/protection/gateway/build-nginx.sh').decode('utf-8')
    version = re.search(r'(?m)^version=([0-9]+\.[0-9]+\.[0-9]+)$', source)
    digest = re.search(r'(?m)^digest=([a-f0-9]{64})$', source)
    pkg.require(version and digest, 'Cannot resolve pinned Nginx source.')
    name = 'nginx-' + version.group(1)
    data = pkg.snapshot(folder / f'{name}.tar.gz')
    pkg.require(pkg.sha(data) == digest.group(1), 'Expected the verified Nginx source used to build the lab.')
    with tarfile.open(fileobj=io.BytesIO(data), mode='r:gz') as archive:
        member = archive.getmember(f'{name}/LICENSE')
        pkg.require(member.isfile() and 0 < member.size < 64 << 10, 'Missing Nginx license.')
        license_text = archive.extractfile(member).read()
    return license_text, version.group(1)

def rust_licenses():
    run = subprocess.run(['rustc', '--print', 'sysroot'], check=True, stdin=subprocess.DEVNULL,
                         capture_output=True, timeout=15, text=True)
    folder = Path(run.stdout.strip()) / 'share/doc/rust'
    pkg.require(folder.is_absolute(), 'Expected a local Rust toolchain.')
    # Keep the complete library attributions as inert text.
    return {
        'third_party/rust-library.txt': pkg.snapshot(folder / 'COPYRIGHT-library.html'),
        **{f'third_party/rust-{name}.txt': pkg.snapshot(folder / f'licenses/{name}.txt')
           for name in ['MIT', 'Apache-2.0']},
    }

def guide(revision, name, path):
    data = committed(revision, path)
    if name in {'README.md', 'README.ru.md'}:
        data = data.replace(b'](protection-lab.ru.md)', b'](README.ru.md)')
        data = data.replace(b'](protection-lab.md)', b'](README.md)')
    return data

def inputs(revision, evidence, tools, cache):
    seconds, digests = proof(evidence, revision)
    files = {name: body for name, body in pkg.materials(revision).items() if not name.startswith('RUN.')}
    files.update({name: guide(revision, name, path) for name, path in GUIDES.items()})
    for role, name in PARTS.items():
        folder = cache if role == 'nginx' else tools
        payload = pkg.binary(folder / name, digests[role],
                             'linux' if role == 'collector' else 'darwin')
        pkg.require(not any(prefix in payload for prefix in (
            b'/' + b'Users/', b'/private/' + b'tmp/', b'/private/' + b'var/',
            b'/' + b'home/', b'/var/' + b'folders/',
            os.fsencode(str(ROOT) + '/'))), 'Rebuild without local paths in ' + name + '.')
        files[f'bin/{name}'] = payload
    files['third_party/nginx.LICENSE'], version = nginx_license(revision, cache)
    files.update(rust_licenses())
    manifest = {
        'kit': 'v0.2.0-rc.3', 'revision': revision, 'host': 'darwin-arm64',
        'guest': 'linux-arm64', 'nginx': version, 'signed': False,
        'exercise_report_sha256': pkg.sha(evidence), 'tested_lease_seconds': seconds,
        'default_lease_seconds': 600,
        'programs': {name: digests[role] for role, name in PARTS.items()},
    }
    files['manifest.json'] = (json.dumps(manifest, sort_keys=True, indent=2) + '\n').encode('ascii')
    return files

def package(output, evidence):
    pkg.require(Path.cwd() == ROOT, 'Run from the checkout root.')
    pkg.require(os.geteuid() != 0, 'Use an ordinary local account.')
    pkg.require(output.is_absolute() and output.name, 'Choose a fresh absolute output directory.')
    revision = pkg.head()
    tools = ROOT / '.work/protection-tools'
    cache = Path(os.environ.get('BLUE_PROTECTION_CACHE', str(tools / 'nginx-cache')))
    files = inputs(revision, pkg.snapshot(evidence), tools, cache)
    stamp = int(pkg.git('show', '-s', '--format=%ct', revision).strip())
    name = PREFIX + '.tar.gz'
    with pkg.directory(output.parent) as parent:
        os.mkdir(output.name, 0o700, dir_fd=parent)
        fd = os.open(output.name, pkg.DIRECTORY, dir_fd=parent)
        try:
            with os.fdopen(os.open(name, os.O_CREAT | os.O_EXCL | os.O_RDWR, 0o600, dir_fd=fd), 'w+b') as handle:
                result = pkg.archive(handle, PREFIX, files, stamp)
            with os.fdopen(os.open(name + '.sha256', os.O_CREAT | os.O_EXCL | os.O_WRONLY,
                                   0o600, dir_fd=fd), 'w', encoding='ascii') as checksum:
                checksum.write(result['sha256'] + '  ' + name + '\n')
                checksum.flush()
                os.fsync(checksum.fileno())
            os.fsync(fd)
        finally:
            os.close(fd)
    return {**result, 'revision': revision, 'members': len(files) + 1}

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--evidence', required=True, type=Path)
    parser.add_argument('--output', required=True, type=Path)
    args = parser.parse_args()
    try:
        print(json.dumps(package(args.output, args.evidence), sort_keys=True))
    except (pkg.Invalid, OSError, ValueError, KeyError, subprocess.SubprocessError, tarfile.TarError) as err:
        parser.exit(1, str(err) + '\n' if isinstance(err, pkg.Invalid)
                    else 'Check the private paths, verified binary digests and complete evidence.\n')

if __name__ == '__main__':
    main()
