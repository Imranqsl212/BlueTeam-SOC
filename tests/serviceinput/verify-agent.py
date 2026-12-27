"""Run the complete node service exercise inside a disposable local Linux guest."""

import argparse
from hashlib import sha256
import json
import os
from pathlib import Path
import shlex
import subprocess
import sys
import tarfile
import tempfile
import io

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'ops' / 'service-input'))
import package
from archive import Invalid, require, snapshot

IMAGE = 'debian:bookworm-slim'
GUEST = r'''
umask 077
test "$(id -u)" = 12000
test "$(awk '/^CapEff:/ {print $2}' /proc/self/status)" = 0000000000000000
test "$(awk '/^NoNewPrivs:/ {print $2}' /proc/self/status)" = 1
awk 'NR > 1 && $1 != "lo" {exit 1}' /proc/net/route
for unwanted in go gcc rustc node; do
    if command -v "$unwanted" >/dev/null; then exit 1; fi
done
mkdir -m 700 "$HOME"
mkdir -m 700 /node-capacity/trial
cd "$HOME"
tar -xf -
sha256sum --status -c inputs.sha256
archive=blue-soc-node-linux-$GUEST_ARCH.tar.gz
sha256sum --status -c "$archive.sha256"
mkdir -m 700 "$HOME/bluesoc-node"
tar -xzf "$archive" -C "$HOME/bluesoc-node"
cd "$HOME/bluesoc-node"
mv -T "blue-soc-node-linux-$GUEST_ARCH" kit
(cd kit && sha256sum --status -c SHA256SUMS)
if [ "$CHECK_STORE" = yes ]; then
    "$HOME/acceptance" -test.list '^TestCustomServiceToJournal$' | grep -qx TestCustomServiceToJournal
fi
if [ "${CHECK_SERVICE_FILE:-no}" = yes ]; then
    "$HOME/acceptance" -test.list '^TestCustomServiceFile$' | grep -qx TestCustomServiceFile
    exec "$HOME/acceptance" -test.v -test.timeout=140s -test.run '^TestCustomServiceFile$'
fi
if [ "$CHECK_CONTROL" = yes ]; then
    "$HOME/acceptance" -test.list '^TestCustomControlRecord$' | grep -qx TestCustomControlRecord
    exec "$HOME/acceptance" -test.v -test.timeout=140s -test.run '^TestCustomControlRecord$'
fi
if [ "$CHECK_GUIDE" = yes ]; then
    "$HOME/acceptance" -test.list '^TestLinuxNodeGuide$' | grep -qx TestLinuxNodeGuide
    exec "$HOME/acceptance" -test.v -test.timeout=140s -test.run '^TestLinuxNodeGuide$'
fi
exec "$HOME/acceptance" -test.v -test.timeout=140s
'''


def prepare_inputs(args):
    target, files = package.read_package(args.kit, args.sha256)
    kit = snapshot(args.kit, 64 << 20)
    require(sha256(kit).hexdigest() == args.sha256, 'Linux kit changed after verification.')
    inputs = {
        args.kit.name: kit,
        args.kit.name + '.sha256': f'{args.sha256}  {args.kit.name}\n'.encode('ascii'),
    }
    require(bool(args.previous_setup) == bool(args.previous_sha256), 'Supply both previous setup arguments.')
    if args.previous_setup:
        previous = snapshot(args.previous_setup, 64 << 20)
        require(sha256(previous).hexdigest() == args.previous_sha256 and
                b'bluesoc/cmd/bluesoc-setup' in previous, 'Select a verified previous Linux installer.')
        package.executable(previous, target)
        inputs['previous'] = previous
    return target.split('-')[1], inputs, sha256(files[package.SETUP]).hexdigest()


def build_probe(arch, tmp, zig=None, control=False, guide=False, service_file=False):
    binary = tmp / 'acceptance'
    env = dict(os.environ, GOOS='linux', GOARCH=arch, GOTOOLCHAIN='local', GOWORK='off', GOFLAGS='',
               CGO_ENABLED='0', GOPROXY='off', GOSUMDB='off', GOVCS='*:off')
    flags = ['-tags=bluesoc_service_lab']
    if zig is not None:
        require(zig.is_absolute() and zig.is_file() and not zig.is_symlink() and os.access(zig, os.X_OK),
                'Select a trusted local Zig executable by its absolute path.')
        target = {'arm64': 'aarch64-linux-musl', 'amd64': 'x86_64-linux-musl'}[arch]
        env.update(CC=shlex.join([str(zig), 'cc', '-target', target]), CGO_ENABLED='1',
                   CGO_CFLAGS='-O1 -g0', GOMAXPROCS='1')
        env.setdefault('ZIG_GLOBAL_CACHE_DIR', str(tmp / 'zig-global'))
        env.setdefault('ZIG_LOCAL_CACHE_DIR', str(tmp / 'zig-local'))
        flags = ['-tags=bluesoc_service_lab,sqlite_omit_load_extension,netgo,osusergo',
                 '-ldflags=-linkmode=external -extldflags=-static']
    if control or service_file:
        flags[0] += ',bluesoc_synthetic_file'
    if service_file:
        flags[0] += ',bluesoc_service_file'
    if guide:
        flags[0] += ',bluesoc_node_guide'
    subprocess.run(['go', 'test', '-c', '-p', '1', *flags, '-trimpath',
                    '-mod=readonly', '-buildvcs=false', '-o', binary, './tests/serviceinput'],
                   env=env, cwd=ROOT, check=True, timeout=240)
    return snapshot(binary, 64 << 20)


def transfer(stream, inputs):
    table = ''.join(f'{sha256(data).hexdigest()}  {name}\n' for name, data in inputs.items()).encode('ascii')
    with tarfile.open(fileobj=stream, mode='w', format=tarfile.USTAR_FORMAT) as bundle:
        for name, data in {**inputs, 'inputs.sha256': table}.items():
            member = tarfile.TarInfo(name)
            member.mode = 0o700 if name in ('acceptance', 'previous') else 0o600
            member.size = len(data)
            bundle.addfile(member, io.BytesIO(data))
    stream.seek(0)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument('kit', type=Path)
    parser.add_argument('sha256')
    parser.add_argument('--previous-setup', type=Path)
    parser.add_argument('--previous-sha256')
    parser.add_argument('--context', choices=('desktop-linux', 'default'),
                        default='desktop-linux' if sys.platform == 'darwin' else 'default')
    parser.add_argument('--allow-translation', action='store_true')
    parser.add_argument('--zig', type=Path,
                        help='Use this local cross compiler to include the full SQLite service exercise')
    separate = parser.add_mutually_exclusive_group()
    separate.add_argument('--control-record-only', action='store_true',
                          help='Authorize one synthetic control file in the guest, independently of A13. Requires --zig.')
    separate.add_argument('--service-file-only', action='store_true',
                          help='Compare one synthetic file in a separate guest through Fleet and Services. Requires --zig.')
    separate.add_argument('--guide-only', action='store_true',
                          help='Check the documented installation, Minimal and Custom example commands separately.')
    args = parser.parse_args()
    if args.control_record_only:
        require(args.zig is not None and args.previous_setup is None and args.previous_sha256 is None,
                'The separate synthetic file check needs --zig and no previous installer.')
    if args.service_file_only:
        require(args.zig is not None and args.previous_setup is None and args.previous_sha256 is None,
                'The separate service file check needs --zig and no previous installer.')
    if args.guide_only:
        require(args.zig is None and args.previous_setup is None and args.previous_sha256 is None,
                'The separate guide check uses neither --zig nor a previous installer.')
    arch, inputs, setup = prepare_inputs(args)
    docker = ['docker', '--context', args.context]
    endpoint = subprocess.check_output(docker + ['context', 'inspect', args.context, '--format',
                                                 '{{.Endpoints.docker.Host}}'], text=True, timeout=10)
    require(endpoint.startswith('unix:///'), 'Use a local Docker socket.')
    info = subprocess.check_output(docker + ['image', 'inspect', IMAGE, '--format',
                                              '{{.Id}} {{.Os}} {{.Architecture}} {{json .Config.Volumes}}'],
                                   text=True, timeout=10)
    image, system, cpu, mounts = info.strip().split(' ', 3)
    require(system == 'linux' and cpu in ('amd64', 'arm64') and json.loads(mounts) in (None, {}),
            'Use a cached Linux image without volumes.')
    require(cpu == arch or args.allow_translation, 'Use the native CPU or explicitly allow translation.')
    with tempfile.TemporaryDirectory(prefix='blue-node-') as tmp, tempfile.TemporaryFile() as stream:
        inputs['acceptance'] = build_probe(arch, Path(tmp), args.zig, control=args.control_record_only,
                                           guide=args.guide_only, service_file=args.service_file_only)
        transfer(stream, inputs)
        metadata = {
            'target': 'linux-' + arch, 'image_id': image, 'image_arch': cpu, 'translated': arch != cpu,
            'network': 'none', 'systemd': False, 'reboot': False,
            'host_mounts': 0, 'kit_sha256': args.sha256, 'previous_setup_sha256': args.previous_sha256,
            'service_store': args.zig is not None, 'test_capacity_mib': 2,
            'same_setup': args.previous_sha256 == setup, 'setup_sha256': setup,
            'exercise_sha256': sha256(inputs['acceptance']).hexdigest(),
        }
        if args.control_record_only:
            metadata['exercise'] = 'synthetic-control-record'
        if args.service_file_only:
            metadata['exercise'] = 'synthetic-service-file'
        if args.guide_only:
            metadata['exercise'] = 'node-guide'
        print(json.dumps(metadata, sort_keys=True), flush=True)
        # Keep the product's 512 MiB evidence reserve available after the
        # programs are unpacked. tmpfs allocates only the written pages.
        volume, memory = ('768m', '896m') if args.zig else ('256m', '512m')
        fresh = ['run', '--rm', '--pull', 'never', '-i', '--init', '--read-only', '--network', 'none',
                 '--tmpfs', f'/tmp:rw,exec,nosuid,nodev,size={volume},mode=1777',
                 '--tmpfs', '/node-capacity:rw,noexec,nosuid,nodev,size=2m,mode=1777',
                 '--user', '12000:12000', '--cap-drop', 'ALL', '--security-opt', 'no-new-privileges',
                 '--cpus', '1', '--pids-limit', '96', '--memory', memory, '--memory-swap', memory,
                 '--log-driver', 'none', '-e', 'HOME=/tmp/authorized', '-e', 'GUEST_ARCH=' + arch,
                 '-e', 'CHECK_STORE=' + ('yes' if args.zig is not None else 'no'),
                 '-e', 'CHECK_CONTROL=' + ('yes' if args.control_record_only else 'no'),
                 '-e', 'CHECK_GUIDE=' + ('yes' if args.guide_only else 'no'),
                 *(['-e', 'CHECK_SERVICE_FILE=yes'] if args.service_file_only else []),
                 '-e', 'BLUESOC_SERVICE_LAB=isolated', '--entrypoint', '/usr/bin/timeout',
                 image, '155', 'sh', '-eu', '-c', GUEST]
        result = subprocess.run(docker + fresh, stdin=stream, timeout=180)
        if result.returncode == 0:
            label = 'Custom control record' if args.control_record_only else 'Node guide' if args.guide_only else 'A13'
            if args.service_file_only:
                label = 'Custom service file'
            print(label + ' ' + ('EMULATED' if cpu != arch else 'CONTAINER PASS'), flush=True)
        return result.returncode


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (Invalid, OSError, subprocess.SubprocessError) as exc:
        sys.exit(str(exc))
