"""Exercise the Linux Lite VPS kit in a disposable private guest."""

import argparse
from hashlib import sha256
from importlib.util import module_from_spec, spec_from_file_location
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'ops' / 'service-vps'))
import package
from linux_kit import Invalid, archive, require

IMAGE = 'debian:bookworm-slim'
GUEST = r'''
umask 077
test "$(id -u)" = 12000
test "$(awk '/^CapEff:/ {print $2}' /proc/self/status)" = 0000000000000000
test "$(awk '/^NoNewPrivs:/ {print $2}' /proc/self/status)" = 1
awk 'NR > 1 && $1 != "lo" {exit 1}' /proc/net/route
for item in node npm go gcc make docker; do
    if command -v "$item" >/dev/null; then exit 1; fi
done
mkdir -m 700 "$HOME"
mkdir -m 700 /site-capacity/trial
cd "$HOME"
tar -xf -
sha256sum --status -c inputs.sha256
archive=blue-soc-vps-linux-$GUEST_ARCH.tar.gz
for name in bluesoc-vps upgrade; do
    mkdir -m 700 "$HOME/$name"
    tar -xzf "$archive" --strip-components=1 -C "$HOME/$name"
    (cd "$HOME/$name" && sha256sum --status -c SHA256SUMS)
done
if [ "$CHECK_NODE" = yes ]; then
    mkdir -m 700 "$HOME/node-kit"
    tar -xzf "blue-soc-node-linux-$GUEST_ARCH.tar.gz" --strip-components=1 -C "$HOME/node-kit"
    (cd "$HOME/node-kit" && sha256sum --status -c SHA256SUMS)
    "$HOME/acceptance" -test.list '^TestLocalAgentOnVPS$' | grep -qx TestLocalAgentOnVPS
fi
if [ "$CHECK_UNIT_COMMANDS" = yes ]; then
    test "$CHECK_NODE" = yes
    "$HOME/acceptance" -test.list '^TestUserUnitCommands$' | grep -qx TestUserUnitCommands
    exec "$HOME/acceptance" -test.timeout=150s -test.v -test.run '^TestUserUnitCommands$'
fi
if [ "$CHECK_PAIR" = yes ] || [ "$CHECK_EXPORTS" = yes ]; then
    if [ "$CHECK_PAIR" = yes ]; then
        "$HOME/acceptance" -test.list '^TestPackagedCheckPair$' | grep -qx TestPackagedCheckPair
        "$HOME/acceptance" -test.timeout=10s -test.v -test.run '^TestPackagedCheckPair$'
    fi
    if [ "$CHECK_EXPORTS" = yes ]; then
        "$HOME/acceptance" -test.list '^TestPackagedPrepareExport$' | grep -qx TestPackagedPrepareExport
        "$HOME/acceptance" -test.timeout=10s -test.v -test.run '^TestPackagedPrepareExport$'
    fi
    exit 0
fi
exec "$HOME/acceptance" -test.timeout=150s -test.v -test.skip '^Test(UserUnitCommands|PackagedCheckPair|PackagedPrepareExport)$'
'''


def node_input(path, checksum, target):
    """Require an independently verified agent package for the same release and CPU."""
    require(bool(path) == bool(checksum), 'Supply both --node-kit and --node-sha256.')
    if not path:
        return {}
    spec = spec_from_file_location('local_node_kit', ROOT / 'ops' / 'service-input' / 'package.py')
    node = module_from_spec(spec)
    spec.loader.exec_module(node)
    node_target, files = node.read_package(path, checksum)
    require(node_target == target and json.loads(files['manifest.json'])['kit'] == package.KIT,
            'Use a matching Linux node package for this site.')
    data = archive.snapshot(path, 64 << 20)
    require(sha256(data).hexdigest() == checksum, 'Node kit changed after verification.')
    return {path.name: data}


def runner(arch, tmp):
    env = dict(os.environ, GOOS='linux', GOARCH=arch, GOPROXY='off', GOSUMDB='off', GOVCS='*:off',
               GOWORK='off', GOFLAGS='', GOTOOLCHAIN='local', CGO_ENABLED='0')
    path = tmp / 'acceptance'
    subprocess.run(['go', 'test', '-c', '-p', '1', '-trimpath', '-mod=readonly', '-buildvcs=false',
                    '-tags=bluesoc_site_lab', '-o', path, './tests/servicevps'],
                   cwd=ROOT, env=env, timeout=180, check=True)
    return archive.snapshot(path, 32 << 20)


def transfer(stream, files):
    table = ''.join(f'{sha256(data).hexdigest()}  {name}\n' for name, data in files.items())
    with tarfile.open(fileobj=stream, mode='w', format=tarfile.USTAR_FORMAT) as bundle:
        for name, data in {**files, 'inputs.sha256': table.encode('ascii')}.items():
            header = tarfile.TarInfo(name)
            header.mode = 0o700 if name == 'acceptance' else 0o600
            header.size = len(data)
            bundle.addfile(header, io.BytesIO(data))
    stream.seek(0)


def exercise(command, image, stream, pair, exports):
    """Reuse the verified stream. Finish each guest before the next starts."""
    def run(check_pair, check_exports, seconds):
        options = ['-e', 'CHECK_PAIR=' + ('yes' if check_pair else 'no'),
                   '-e', 'CHECK_EXPORTS=' + ('yes' if check_exports else 'no'),
                   '--entrypoint', '/usr/bin/timeout', image, str(seconds), 'sh', '-eu', '-c', GUEST]
        stream.seek(0)
        return subprocess.run(command + options, stdin=stream, timeout=seconds + 15).returncode

    if pair or exports:
        result = run(pair, exports, 35)
        if result:
            return result
        print('Offline commands passed in a separate guest', flush=True)
    return run(False, False, 165)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument('kit', type=Path)
    parser.add_argument('sha256')
    parser.add_argument('--node-kit', type=Path, help='optional Linux node package for the combined exercise')
    parser.add_argument('--node-sha256', help='independently verified package checksum')
    parser.add_argument('--unit-commands-only', action='store_true',
                        help='exercise the approved ExecStart commands separately, without systemd or a reboot')
    parser.add_argument('--verify-pair', action='store_true',
                        help='exercise the packaged offline HTTP pair command in a separate guest first')
    parser.add_argument('--verify-exports', action='store_true',
                        help='exercise the packaged Docker, CloudTrail and Cloudflare preparation in a separate guest first')
    parser.add_argument('--context', choices=('desktop-linux', 'default'),
                        default='desktop-linux' if sys.platform == 'darwin' else 'default')
    parser.add_argument('--allow-translation', action='store_true')
    args = parser.parse_args()
    require(not args.unit_commands_only or not (args.verify_pair or args.verify_exports),
            'Run the offline commands separately from the foreground unit exercise.')
    target, members = package.read_package(args.kit, args.sha256)
    arch = target.split('-')[1]
    data = archive.snapshot(args.kit, 64 << 20)
    require(sha256(data).hexdigest() == args.sha256, 'Kit changed after verification.')
    node = node_input(args.node_kit, args.node_sha256, target)
    require(not args.unit_commands_only or bool(node), 'The unit command exercise requires both verified kits.')
    docker = ['docker', '--context', args.context]
    endpoint = subprocess.check_output(docker + ['context', 'inspect', args.context, '--format',
                                                 '{{.Endpoints.docker.Host}}'], text=True, timeout=10)
    require(endpoint.startswith('unix:///'), 'Use a local Docker socket.')
    info = subprocess.check_output(docker + ['image', 'inspect', IMAGE, '--format',
                                              '{{.Id}} {{.Os}} {{.Architecture}} {{json .Config.Volumes}}'],
                                   text=True, timeout=10)
    image, system, cpu, volumes = info.strip().split(' ', 3)
    require(system == 'linux' and cpu in ('amd64', 'arm64') and json.loads(volumes) in (None, {}),
            'Use a cached Linux image without volumes.')
    require(cpu == arch or args.allow_translation, 'Use the native CPU or explicitly allow translation.')
    with tempfile.TemporaryDirectory(prefix='site-check-') as tmp, tempfile.TemporaryFile() as stream:
        probe = runner(arch, Path(tmp))
        transfer(stream, {args.kit.name: data, 'acceptance': probe, **node})
        meta = json.loads(members['manifest.json'])
        meta.update(image_id=image, image_arch=cpu, translated=arch != cpu, network='none', host_mounts=0, test_capacity_mib=536,
                    kit_sha256=args.sha256, exercise_sha256=sha256(probe).hexdigest(), node_kit_sha256=args.node_sha256,
                    unit_commands_only=args.unit_commands_only, verify_pair=args.verify_pair,
                    verify_exports=args.verify_exports, systemd=False, reboot=False)
        print(json.dumps(meta, sort_keys=True), flush=True)
        command = ['run', '--rm', '--pull', 'never', '-i', '--init', '--read-only', '--network', 'none',
                   '--tmpfs', '/tmp:rw,exec,nosuid,nodev,size=768m,mode=1777',
                   '--tmpfs', '/site-capacity:rw,noexec,nosuid,nodev,size=536m,mode=1777',
                   '--user', '12000:12000', '--cap-drop', 'ALL', '--security-opt', 'no-new-privileges',
                   '--cpus', '1', '--pids-limit', '96', '--memory', '896m', '--memory-swap', '896m',
                   '--log-driver', 'none', '-e', 'HOME=/tmp/authorized', '-e', 'GUEST_ARCH=' + arch,
                   '-e', 'GUEST_TRANSLATED=' + ('yes' if args.allow_translation and cpu != arch else 'no'),
                   '-e', 'CHECK_NODE=' + ('yes' if node else 'no'),
                   '-e', 'CHECK_UNIT_COMMANDS=' + ('yes' if args.unit_commands_only else 'no'),
                   '-e', 'BLUESOC_SITE_LAB=isolated']
        result = exercise(docker + command, image, stream, args.verify_pair, args.verify_exports)
        if result == 0:
            label = 'Unit commands ' if args.unit_commands_only else 'Lite VPS '
            print(label + ('EMULATED' if cpu != arch else 'CONTAINER PASS'), flush=True)
        return result


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (Invalid, OSError, subprocess.SubprocessError) as exc:
        sys.exit(str(exc))
