"""Run the packaged CLI in a disposable, offline, unprivileged Linux guest."""

import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shlex
import stat
import subprocess
import sys
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[2]
IMAGE = 'debian:bookworm-slim'
GUEST = r'''
umask 077
test "$(id -u)" = 10001
mkdir -m 700 "$HOME"
cd "$HOME"
tar -xf -
sha256sum --status -c inputs.sha256
exec ./acceptance -test.run '^TestLinuxInbox(Guest|Queue)$' -test.timeout 40s -test.v
'''


def require(value, message):
    if not value:
        raise ValueError(message)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def read_file(path, limit):
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as source:
        info = os.fstat(source.fileno())
        require(stat.S_ISREG(info.st_mode) and 0 < info.st_size <= limit, 'Expected a bounded kit file.')
        data = source.read(limit + 1)
        require(len(data) == info.st_size, 'Kit changed while being read.')
        return data


def inputs(directory, expected):
    require(directory.is_absolute() and not directory.is_symlink(), 'Use the absolute kit directory.')
    manifest = read_file(directory / 'SHA256SUMS', 4096)
    require(digest(manifest) == expected, 'Checksum manifest has changed.')
    items = {}
    for line in manifest.decode('ascii').splitlines():
        match = re.fullmatch(r'([a-f0-9]{64})  ([A-Za-z0-9.-]+)', line)
        require(match and match[2] not in items, 'Invalid or repeated checksum line.')
        items[match[2]] = match[1]
    require(set(items) == {'blue-inbox-linux-amd64', 'blue-inbox-linux-arm64',
                           'blue-inbox.service', 'go.LICENSE', 'LICENSE', 'NOTICE', 'README.md', 'README.ru.md'},
            'Unexpected kit contents.')
    return items


def compile_fixture(directory, arch, zig):
    target = directory / 'acceptance'
    env = dict(os.environ, CGO_ENABLED='0', GOOS='linux', GOARCH=arch, GOENV='off',
               GOWORK='off', GOFLAGS='', GOPROXY='off', GOSUMDB='off', GOVCS='*:off',
               GOTOOLCHAIN='local', GOMAXPROCS='1')
    flags = ['-tags=bluesoc_inbox_lab']
    if zig is not None:
        require(zig.is_absolute() and zig.is_file() and not zig.is_symlink() and os.access(zig, os.X_OK),
                'Select a trusted local Zig executable by its absolute path.')
        triple = {'arm64': 'aarch64-linux-musl', 'amd64': 'x86_64-linux-musl'}[arch]
        env.update(CC=shlex.join([str(zig), 'cc', '-target', triple]), CGO_ENABLED='1',
                   CGO_CFLAGS='-O1 -g0')
        env.setdefault('ZIG_GLOBAL_CACHE_DIR', str(directory / 'zig-global'))
        env.setdefault('ZIG_LOCAL_CACHE_DIR', str(directory / 'zig-local'))
        flags = ['-tags=bluesoc_inbox_lab,sqlite_omit_load_extension,netgo,osusergo',
                 '-ldflags=-linkmode=external -extldflags=-static']
    subprocess.run(['go', 'test', '-c', '-p', '1', '-mod=readonly', '-trimpath', '-buildvcs=false',
                    *flags, '-o', target, './tests/serviceinbox'],
                   env=env, cwd=ROOT, check=True, timeout=240)
    return read_file(target, 24 << 20)


def transfer(stream, binary, fixture):
    files = {'blue-inbox': binary, 'acceptance': fixture}
    files['inputs.sha256'] = ''.join(f'{digest(data)}  {name}\n' for name, data in files.items()).encode('ascii')
    with tarfile.open(fileobj=stream, mode='w', format=tarfile.USTAR_FORMAT) as archive:
        for name, data in files.items():
            member = tarfile.TarInfo(name)
            member.mode = 0o600 if name == 'inputs.sha256' else 0o700
            member.size = len(data)
            archive.addfile(member, io.BytesIO(data))
    stream.seek(0)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument('kit', type=Path)
    parser.add_argument('manifest_sha256')
    parser.add_argument('--context', choices=['desktop-linux', 'default'],
                        default='desktop-linux' if sys.platform == 'darwin' else 'default')
    parser.add_argument('--zig', type=Path,
                        help='Use a local Zig cross compiler to exercise the SQLite sender under disk pressure.')
    parser.add_argument('--also-emulated', action='store_true',
                        help='After the native check, test x64 under existing ARM64 translation.')
    parser.add_argument('--emulated-memory-mib', type=int, choices=[96, 192], default=96,
                        help='Memory limit of the optional emulation guest only.')
    args = parser.parse_args()
    require(args.also_emulated or args.emulated_memory_mib == 96, 'Select emulation for an emulation limit.')
    items = inputs(args.kit, args.manifest_sha256)
    docker = ['docker', '--context', args.context]
    endpoint = subprocess.check_output(docker + ['context', 'inspect', args.context, '--format',
                                                 '{{.Endpoints.docker.Host}}'], text=True, timeout=10)
    require(endpoint.startswith('unix:///'), 'Only a local Docker Unix socket is supported.')
    details = subprocess.check_output(docker + ['image', 'inspect', IMAGE, '--format',
                                                 '{{.Id}} {{.Os}} {{.Architecture}} {{json .Config.Volumes}}'],
                                      text=True, timeout=10)
    image, system, cpu, volumes = details.strip().split(' ', 3)
    require(re.fullmatch('sha256:[a-f0-9]{64}', image) and system == 'linux'
            and cpu in ('amd64', 'arm64') and json.loads(volumes) in (None, {}),
            'Use a cached Linux image without volumes.')
    require(cpu == 'arm64' or not args.also_emulated, 'Translation is supported only for x64 in an ARM64 guest.')
    with tempfile.TemporaryDirectory(prefix='blue-inbox-check-') as temp:
        fixture = compile_fixture(Path(temp), cpu, args.zig)
        for arch in ([cpu, 'amd64'] if args.also_emulated else [cpu]):
            name = f'blue-inbox-linux-{arch}'
            binary = read_file(args.kit / name, 16 << 20)
            require(digest(binary) == items[name], 'Executable changed after verification.')
            mode = 'NATIVE' if cpu == arch else 'EMULATED'
            memory = '96m' if cpu == arch else f'{args.emulated_memory_mib}m'
            print(json.dumps(dict(image_id=image, guest=cpu, executable=arch, mode=mode, network='none',
                                  host_mounts=0, memory=memory, binary_sha256=digest(binary),
                                  sqlite_queue=args.zig is not None,
                                  fixture_sha256=digest(fixture)),
                             sort_keys=True), flush=True)
            with tempfile.TemporaryFile() as stream:
                transfer(stream, binary, fixture)
                command = ['run', '--rm', '--pull', 'never', '--network', 'none', '--read-only', '--init', '-i',
                           '--user', '10001:10001', '--cap-drop', 'ALL', '--security-opt', 'no-new-privileges',
                           '--cgroupns', 'private',
                           '--tmpfs', '/tmp:rw,exec,nosuid,nodev,size=48m,mode=1777',
                           '--tmpfs', '/state:rw,noexec,nosuid,nodev,size=6m,mode=1777', '-e', 'TMPDIR=/state',
                           '--pids-limit', '48', '--cpus', '0.5', '--memory', memory, '--memory-swap', memory,
                           '--log-driver', 'none', '-e', 'GOMAXPROCS=1', '-e', 'HOME=/tmp/inbox',
                           '-e', 'BLUE_INBOX_GUEST_ARCH=' + arch,
                           '-e', 'BLUE_INBOX_QUEUE=' + ('yes' if args.zig else 'no'),
                           '--entrypoint', '/usr/bin/timeout',
                           image, '50', 'sh', '-eu', '-c', GUEST]
                result = subprocess.run(docker + command, stdin=stream, text=True, stdout=subprocess.PIPE,
                                        stderr=subprocess.STDOUT, timeout=75)
                print(result.stdout, end='', flush=True)
                require(result.returncode == 0 and '--- PASS: TestLinuxInboxGuest ' in result.stdout
                        and 'manual_requests=5 statuses=202,202,507,200,202 retained=3 unread=2 checked=1 restart=1 '
                        'local_check_507=1' in result.stdout
                        and 'standalone_checks=2 selected=2 replayed=2 unread=0 rejected_offline=2 '
                        'receipt_lookups=3' in result.stdout,
                        'Linux inbox exercise did not complete.')
                if args.zig is not None:
                    marker = ('queue=SQLite pressure_bytes=3145728,0 retries_507=4 accepted=5 incidents=2 '
                              'recoveries=2 duplicates=0 checkouts=1 restart=1 integrity=ok receipt_zero_free=1')
                    require('--- PASS: TestLinuxInboxQueue ' in result.stdout and marker in result.stdout,
                            'SQLite sender and receiver pressure exercise did not complete.')
            print(f'Blue Inbox {arch} {mode} PASS', flush=True)


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(str(error))
