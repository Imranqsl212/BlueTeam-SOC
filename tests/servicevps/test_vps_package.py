"""Check the offline VPS package builder with inert ELF headers."""

from contextlib import ExitStack, redirect_stdout
from importlib.util import module_from_spec, spec_from_file_location
import io
import json
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
spec = spec_from_file_location('vps_kit', ROOT / 'ops' / 'service-vps' / 'package.py')
kit = module_from_spec(spec)
spec.loader.exec_module(kit)

# Exercise only these fixed snippets with the synthetic kits below.
UPGRADE = '''cd "$HOME/verified-console-next" &&
sha256sum -c SHA256SUMS &&
(cd "$HOME/verified-inbox-next" && sha256sum -c SHA256SUMS) &&
sh one-site.sh upgrade "$HOME/verified-inbox-next" &&
sh one-site.sh review'''
ENABLE_NEXT = '''sh one-site.sh enable NEW_REVIEWED_DIGEST &&
sh one-site.sh status'''


def load_script(name, path):
    loader = spec_from_file_location(name, ROOT / path)
    module = module_from_spec(loader)
    loader.loader.exec_module(module)
    return module


def program(cpu, role, dynamic=False):
    header = bytearray(64 + 56)
    header[:7] = b'\x7fELF\x02\x01\x01'
    header[16:18] = b'\x02\x00'
    header[18:20] = cpu.to_bytes(2, 'little')
    header[32] = 64
    header[54], header[56] = 56, 1
    header[64] = 3 if dynamic else 1
    marker = (b'bluesoc/internal/app CGO_ENABLED=1 service-inputs web/dist fleet-listen confirm_local_check local-readiness-v1'
              b' Usage: bluesoc check-pair -nginx bluesoc/internal/serviceinput.ReviewPair'
              b' Usage: bluesoc prepare-export -format docker|cloudtrail|cloudflare bluesoc/internal/serviceinput.PrepareExport'
              if role == kit.PANEL else b'bluesoc/ops/service-vps')
    return bytes(header) + marker


class VpsKitTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.out = Path(tmp.name).resolve()
        self.panel = self.out / 'original'

    def check_command_block(self, block):
        for line in block.splitlines()[:-1]:
            self.assertTrue(line.endswith((' &&', ' |')), f'unguarded shell step: {line}')
        subprocess.run(['sh', '-n'], input=block, text=True, check=True)

    def test_cpu_programs_permissions_assets_and_guides(self):
        for target, cpu in kit.TARGETS.items():
            panel = program(cpu, kit.PANEL)
            self.panel.write_bytes(panel)
            with patch.object(kit, 'build_manager', return_value=program(cpu, kit.MANAGER)):
                result = kit.build(target, self.panel, kit.digest(panel), self.out)
            path = self.out / result['archive']
            self.assertEqual(kit.digest(path.read_bytes()), result['sha256'])
            got, files = kit.read_package(path, result['sha256'])
            self.assertEqual(got, target)
            self.assertEqual(files[kit.PANEL], panel)
            self.assertEqual(list(files), kit.NAMES)
            for name in (kit.PANEL, kit.MANAGER):
                self.assertEqual(kit.archive.mode(name), 0o700)
            info = json.loads(files['manifest.json'])
            self.assertFalse(info['collector'] or info['automatic_start'] or info['fleet_listener'])
            self.assertEqual(info['management_address'], '127.0.0.1')
            self.assertEqual(info['local_agent_opt_in'], {
                'address': '127.0.0.1', 'workspace': 'fleet-site', 'paired_backup': True})
            guides = [files['README.md'], files['README.ru.md']]
            self.assertIn(b'(README.ru.md)', guides[0])
            self.assertIn(b'(README.md)', guides[1])
            self.assertIn(b'--approve REPLACE_AFTER_REVIEW', files['blue-soc-vps.service'])
            commands = [re.findall(rb'```sh\n(.*?)```', page, re.S) for page in guides]
            self.assertTrue(commands[0])
            self.assertEqual(*commands)
            for block in commands[0]:
                self.check_command_block(block.decode('utf-8'))
            examples = [re.findall(rb'```jsonl\n(.*?)```', page, re.S) for page in guides]
            self.assertEqual(*examples)
            nginx, app, linux = map(json.loads, examples[0][0].splitlines())
            self.assertEqual(nginx['request_id'], app['request_id'])
            self.assertEqual(linux['kind'], 'heartbeat')

    def test_one_site_guide_matches_the_guest_commands(self):
        guest = (ROOT / 'tests/servicevps/owner_linux_test.go').read_text()
        snippets = guest.split('var ownerSteps = []string{', 1)[1].split('\n}', 1)[0]
        expected = re.findall(r'`(.*?)`', snippets, re.S)
        self.assertEqual(len(expected), 5)
        managed = []
        for name in ('one-site.md', 'one-site.ru.md'):
            page = (ROOT / 'docs' / name).read_text()
            systemd, manual = page.split('<!-- manual-profile -->')
            self.assertEqual(re.findall(r'```sh\n(.*?)\n```', manual, re.S), expected)
            managed.append(re.findall(r'```sh\n(.*?)\n```', systemd, re.S))
        self.assertEqual(*managed)
        self.assertIn('sh one-site.sh install "$HOME/verified-inbox"', '\n'.join(managed[0]))
        for block in expected + managed[0]:
            self.check_command_block(block)

    def test_transfer_guides_keep_install_and_upgrade_destinations_separate(self):
        commands = []
        for language in ('', '.ru'):
            page = (ROOT / 'docs' / f'one-site-folder{language}.md').read_text()
            block, = re.findall(r'```sh\n(.*?)\n```', page, re.S)
            self.assertEqual(block.count('MANIFEST_SHA256'), 1)
            self.assertNotIn('one-site.sh', block)
            for key, name in [('console', 'verified-console'), ('inbox', 'verified-inbox')]:
                self.assertIn(f'{key}="$HOME/{name}"', block)
                self.assertIn(f'{key}="$HOME/{name}-next"', page)
                self.assertIn(f'"$HOME/{name}-next"', UPGRADE)
            commands.append(block)
        self.assertEqual(*commands)

    def test_managed_guides_and_arm_installer_work_from_the_package(self):
        panel = program(183, kit.PANEL)
        self.panel.write_bytes(panel)
        with patch.object(kit, 'build_manager', return_value=program(183, kit.MANAGER)):
            built = kit.build('linux-arm64', self.panel, kit.digest(panel), self.out)
        _, files = kit.read_package(self.out / built['archive'], built['sha256'])
        commands = []
        for language, other in (('', '.ru'), ('.ru', '')):
            guide = f'ONE-SITE{language}.md'
            manual = f'README{language}.md'
            page = files[guide].decode()
            self.assertIn(f'({guide})', files[manual].decode())
            self.assertEqual(set(re.findall(r'\]\(([^)]+)\)', page)),
                             {manual, f'ONE-SITE{other}.md'})
            self.assertNotRegex(page, r'manual-profile|\b(?:ops|docs|tests)/|\$HOME/bluesoc-data')
            self.assertNotIn(str(ROOT), page)
            for name in ('owner.token', 'inputs/nginx.jsonl', 'inputs/app.jsonl'):
                self.assertIn('$HOME/blue-soc-site/site/' + name, page)
            blocks = re.findall(r'```sh\n(.*?)\n```', page, re.S)
            self.assertEqual(len(blocks), 8)
            for block in blocks:
                self.check_command_block(block)
                self.assertNotRegex(block, r'\b(?:sudo|git|node|make|python3|go|owner\.token)\b')
            commands.append(blocks)
        self.assertEqual(*commands)
        self.assertEqual(commands[0][0].split(' &&\n'), [
            'umask 077', 'sha256sum -c SHA256SUMS',
            '(cd "$HOME/verified-inbox" && sha256sum -c SHA256SUMS)',
            'sh one-site.sh install "$HOME/verified-inbox"', 'sh one-site.sh review'])
        self.assertEqual(commands[0][1], 'sh one-site.sh enable REVIEWED_DIGEST &&\nsh one-site.sh status')
        self.assertEqual(commands[0][2], 'sh one-site.sh receipt DELIVERY_ID &&\nsh one-site.sh inbox')
        self.assertIn('"$bin/blue-inbox" checkout -dir "$root/receipts" -id REVIEWED_DELIVERY_ID',
                      commands[0][3])
        self.assertTrue(commands[0][4].startswith('sh one-site.sh pause &&\n'))
        self.assertIn('root="$HOME/blue-soc-site" &&\nbin="$root/release-$(cat "$root/current")" &&',
                      commands[0][4])
        self.assertIn('"$bin/blue-inbox" status -dir "$copy/receipts"', commands[0][4])
        self.assertIn('restore "$restore" "$copy/site.db"', commands[0][5])
        self.assertIn('cp -p "$copy/receipts/inbox.json" "$restore/receipts/inbox.json"', commands[0][5])
        self.assertIn('"$bin/blue-inbox" status -dir "$restore/receipts"', commands[0][5])
        self.assertEqual(commands[0][6:], [UPGRADE, ENABLE_NEXT])

        # Exercise fixed commands only. Use the archived launcher in a
        # relocated directory with inert program and user-service doubles.
        self.one_site_fixture(launcher=files['one-site.sh'], cpu='arm64')
        self.one_site('install', self.receiver)
        self.assertFalse(self.units.exists() or (self.home / 'operations').exists())
        digest = (self.site / 'current').read_text().strip()
        self.assertIn('approval ' + digest, self.one_site('review'))
        self.one_site('enable', digest)
        self.assertIn('panel=ready', self.one_site('status'))
        self.assertIn('confirmed-inbox-only', self.one_site('test-inbox'))
        self.assertIn('receipt ' + digest, self.one_site('receipt', digest))
        self.assertEqual(self.one_site('inbox'), 'unread 1\n')
        self.one_site('pause')

    def test_before_one_site_installer_kit_still_verifies(self):
        files = {name: b'fixture' for name in kit.LEGACY_NAMES}
        for name in (kit.PANEL, kit.MANAGER):
            files[name] = program(62, name)
        files['manifest.json'] = kit.manifest(files, 'linux-amd64')
        files['SHA256SUMS'] = kit.checksums(files, kit.LEGACY_NAMES)
        result = kit.write_kit(self.out, kit.PRODUCT, 'linux-amd64', files, kit.read_package)
        self.assertEqual(kit.read_package(self.out / result['archive'], result['sha256']), ('linux-amd64', files))

    def one_site_fixture(self, *, launcher=None, cpu='amd64'):
        # Inert programs and an isolated user-manager double. This test never
        # consults the host's service manager, inbox, HOME or login session.
        self.home = self.out / 'owner home'
        self.receiver = self.home / 'verified-inbox'
        self.console = self.out / 'console'
        self.site = self.home / 'blue-soc-site'
        self.units = self.home / '.config/systemd/user'
        tools = self.out / 'tools'
        for folder in (self.home, self.receiver, self.console, tools):
            folder.mkdir(mode=0o700)

        def helper(name, body):
            path = tools / name
            path.write_text('#!/bin/sh\nset -eu\n' + body + '\n')
            path.chmod(0o700)

        machine = {'amd64': 'x86_64', 'arm64': 'aarch64'}[cpu]
        helper('uname', f'case "$1" in -s) echo Linux ;; -m) echo {machine} ;; *) exit 1 ;; esac')
        helper('id', 'echo 12000')
        mode = '/usr/bin/stat -f %Lp "$3"' if sys.platform == 'darwin' else '/usr/bin/stat -c %a "$3"'
        helper('stat', 'case "$2" in %u) echo 12000 ;; %a) ' + mode + ' ;; *) exit 1 ;; esac')
        helper('flock', 'test "$*" = "-n 9"')
        helper('loginctl', 'echo no')
        helper('systemctl', r'''
test "$1" = --user
printf '%s\n' "$*" >> "$HOME/operations"
case "$2" in
    daemon-reload) ;;
    enable) if test -f "$HOME/no-bus"; then echo "test bus unavailable" >&2; exit 1; fi
            test "$3" = --now && test -f "$HOME/.config/systemd/user/$4" &&
            test -f "$HOME/.config/systemd/user/$5" || exit 1 ;;
    show) echo active ;;
    disable) test "$3" = --now ;;
    *) exit 1 ;;
esac
''')
        self.environment = {'HOME': str(self.home), 'PATH': str(tools) + ':/usr/bin:/bin:/sbin'}
        if launcher is None:
            launcher = (ROOT / 'ops/service-vps/one-site.sh').read_bytes()
        (self.console / 'one-site.sh').write_bytes(launcher)
        (self.console / 'bluesoc-lite').write_bytes(b'original panel bytes')
        (self.console / 'bluesoc-vps').write_text(r'''#!/bin/sh
set -eu
case "$1" in
    init) test "$3" = --inbox; mkdir -m 700 "$2"; printf 'first event' > "$2/evidence" ;;
    review) echo "approval $(sha256sum < "$(dirname "$0")/SHA256SUMS" | cut -d ' ' -f1)" ;;
    status) echo stopped ;;
    diagnose) echo panel=ready ;;
    *) exit 1 ;;
esac
''')
        (self.receiver / ('blue-inbox-linux-' + cpu)).write_text(r'''#!/bin/sh
set -eu
test "$2" = -dir
case "$1" in
    init) test "$4 $5 $6 $7 $8 $9 ${10} ${11}" = "-workspace svc-site -service site -receiver duty -port 19120"
          mkdir -m 700 "$3"; printf 'first receipt' > "$3/history" ;;
    status) test -f "$3/history"; echo retained=1 ;;
    test) echo confirmed-inbox-only ;;
    receipt)
        test "$#" -eq 5 && test "$4" = -id && test -f "$3/history" || exit 1
        if test "$5" = "$(printf '%064d' 0)"; then echo 'receipt not found' >&2; exit 1; fi
        echo "receipt $5" ;;
    list) test "$#" -eq 3 && test -f "$3/history" || exit 1; echo "unread 1" ;;
    *) exit 1 ;;
esac
''')
        self.seal_one_site_fixture()

    def seal_one_site_fixture(self):
        for folder in (self.console, self.receiver):
            checks = ''.join(f'{kit.digest(f.read_bytes())}  {f.name}\n'
                             for f in folder.iterdir() if f.name != 'SHA256SUMS')
            (folder / 'SHA256SUMS').write_text(checks)

    def one_site(self, *args, refusal=None):
        result = subprocess.run(['sh', 'one-site.sh', *args], cwd=self.console, env=self.environment,
                                capture_output=True, text=True, timeout=10)
        if refusal is None:
            self.assertEqual(result.returncode, 0, result.stderr)
        else:
            self.assertNotEqual(result.returncode, 0, result.stdout)
            self.assertIn(refusal, result.stderr)
        return result.stdout

    def test_one_site_lookups_leave_receipts_and_services_untouched(self):
        self.one_site_fixture()
        self.one_site('install', self.receiver)
        delivery = 'a391de80' * 8
        self.one_site('receipt', refusal='Usage:')
        self.one_site('receipt', delivery[:12], refusal='full 64-character delivery ID')
        self.one_site('receipt', delivery.upper(), refusal='lowercase hexadecimal delivery ID')
        self.one_site('receipt', '0' * 64, refusal='receipt not found')
        self.one_site('receipt', delivery, delivery, refusal='Usage:')
        self.one_site('inbox', '-all', refusal='Usage:')
        self.assertEqual(self.one_site('receipt', delivery), 'receipt ' + delivery + '\n')
        self.assertEqual(self.one_site('inbox'), 'unread 1\n')
        self.assertFalse((self.home / 'operations').exists())
        self.assertFalse(self.units.exists())

        self.one_site('enable', (self.site / 'current').read_text().strip())
        self.one_site('pause')
        operations = (self.home / 'operations').read_bytes()
        self.assertEqual(self.one_site('inbox'), 'unread 1\n')
        self.assertEqual(self.one_site('receipt', delivery), 'receipt ' + delivery + '\n')
        self.assertEqual(self.one_site('inbox'), 'unread 1\n')
        self.assertEqual((self.site / 'receipts/history').read_bytes(), b'first receipt')
        self.assertEqual(operations, (self.home / 'operations').read_bytes())
        self.assertFalse(any(self.units.iterdir()))

    def test_one_site_installation_explicit_consent_upgrade_and_removal(self):
        self.one_site_fixture()
        self.one_site('install', self.receiver)
        first = (self.site / 'current').read_text().strip()
        self.assertRegex(first, '^[a-f0-9]{64}$')
        self.one_site('install', self.receiver, refusal='Existing data')
        self.assertIn('approval ' + first, self.one_site('review'))
        self.one_site('enable', 'b' * 64, refusal='Scope or version changed')
        self.one_site('resume', refusal='Run review and enable')
        self.assertFalse(self.units.exists())
        self.assertFalse((self.home / 'operations').exists())
        self.one_site('enable', first)
        panel, inbox = self.units / 'blue-soc-site.service', self.units / 'blue-soc-site-inbox.service'
        self.assertIn('bluesoc-vps run %h/blue-soc-site/site --approve ' + first, panel.read_text())
        self.assertIn('blue-inbox serve -dir %h/blue-soc-site/receipts', inbox.read_text())
        for unit in (panel, inbox):
            self.assertNotRegex(unit.read_text(), 'owner.token|protection-lab|--local-agent|sudo|nginx')
        report = self.one_site('status')
        self.assertIn('continuity unconfirmed', report)
        self.assertIn('panel=ready', report)
        self.assertIn('retained=1', report)
        self.assertIn('confirmed-inbox-only', self.one_site('test-inbox'))
        self.one_site('upgrade', self.receiver, refusal='Pause')
        self.one_site('pause')
        self.assertFalse(panel.exists() or inbox.exists())
        self.one_site('resume')
        self.one_site('pause')
        (self.console / 'bluesoc-lite').write_bytes(b'updated panel bytes')
        self.one_site('upgrade', self.receiver, refusal='checksum mismatch')
        self.assertEqual((self.site / 'current').read_text().strip(), first)
        self.seal_one_site_fixture()
        self.one_site('upgrade', self.receiver)
        second = (self.site / 'current').read_text().strip()
        self.assertNotEqual(first, second)
        self.one_site('resume', refusal='Run review and enable')
        self.one_site('enable', first, refusal='Scope or version changed')
        self.one_site('enable', second)
        self.one_site('remove')
        self.one_site('install', self.receiver, refusal='Existing data')
        self.one_site('upgrade', self.receiver, refusal='Expected a regular file')
        self.assertFalse(panel.exists() or inbox.exists() or list(self.site.glob('release-*')))
        self.assertEqual((self.site / 'site/evidence').read_text(), 'first event')
        self.assertEqual((self.site / 'receipts/history').read_text(), 'first receipt')
        calls = (self.home / 'operations').read_text().splitlines()
        self.assertEqual(calls.count('--user enable --now blue-soc-site-inbox.service blue-soc-site.service'), 3)
        self.assertEqual(calls.count('--user disable --now blue-soc-site.service'), 3)

    def test_managed_upgrade_rechecks_both_new_kits_before_switching(self):
        self.one_site_fixture()
        self.one_site('install', self.receiver)
        first = (self.site / 'current').read_text().strip()
        self.one_site('enable', first)
        self.one_site('pause')
        previous = self.site / ('release-' + first)
        self.console = shutil.copytree(self.console, self.home / 'verified-console-next')
        self.receiver = shutil.copytree(self.receiver, self.home / 'verified-inbox-next')
        (self.console / 'bluesoc-lite').write_bytes(b'next panel')
        receiver = self.receiver / 'blue-inbox-linux-amd64'
        receiver.write_bytes(receiver.read_bytes() + b'\n# next receiver\n')
        for folder in (self.console, self.receiver):
            (folder / 'NOTICE').write_bytes(b'reviewed')
        self.seal_one_site_fixture()

        def run(block, cwd):
            return subprocess.run(['sh', '-c', block], cwd=cwd, env=self.environment,
                                  capture_output=True, text=True, timeout=10)

        # A non-program file proves that the guide checks each entire kit.
        for folder in (self.console, self.receiver):
            (folder / 'NOTICE').write_bytes(b'changed')
            result = run(UPGRADE, self.home)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual((self.site / 'current').read_text().strip(), first)
            self.assertFalse(any(self.units.iterdir()))
            (folder / 'NOTICE').write_bytes(b'reviewed')
        result = run(UPGRADE, self.home)
        self.assertEqual(result.returncode, 0, result.stderr)
        second = (self.site / 'current').read_text().strip()
        self.assertNotEqual(first, second)
        self.assertIn('approval ' + second, result.stdout)
        self.assertFalse(any(self.units.iterdir()))
        current = self.site / ('release-' + second)
        self.assertEqual((previous / 'bluesoc-lite').read_bytes(), b'original panel bytes')
        self.assertEqual((current / 'bluesoc-lite').read_bytes(), b'next panel')
        self.assertEqual((current / 'blue-inbox').read_bytes(), receiver.read_bytes())
        self.one_site('resume', refusal='Run review and enable')
        self.one_site('enable', first, refusal='Scope or version changed')
        result = run(ENABLE_NEXT.replace('NEW_REVIEWED_DIGEST', second), self.console)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('panel=ready', result.stdout)
        self.assertIn('retained=1', result.stdout)

    def test_one_site_can_retry_corrupt_kit_and_interrupted_registration(self):
        self.one_site_fixture()
        panel = self.console / 'bluesoc-lite'
        original = panel.read_bytes()
        panel.write_bytes(b'different bytes')
        self.one_site('install', self.receiver, refusal='checksum mismatch')
        self.assertFalse(self.site.exists())
        self.assertFalse((self.home / 'operations').exists())
        panel.write_bytes(original)
        self.one_site('install', self.receiver)
        first = (self.site / 'current').read_text().strip()
        fault = self.home / 'no-bus'
        fault.touch()
        failed = self.one_site('enable', first, refusal='test bus unavailable')
        self.assertNotIn('Start requested', failed)
        fault.unlink()
        self.one_site('resume')
        self.one_site('pause')
        self.one_site('upgrade', self.receiver)
        self.assertFalse(list(self.site.glob('.stage.*')))
        self.one_site('resume', refusal='Run review and enable')
        self.one_site('enable', first)
        self.assertEqual((self.site / 'site/evidence').read_text(), 'first event')
        self.assertEqual((self.site / 'receipts/history').read_text(), 'first receipt')

    def test_one_site_does_not_take_over_a_unit_or_another_directory(self):
        self.one_site_fixture()
        self.one_site('install', self.receiver)
        first = (self.site / 'current').read_text().strip()
        (self.home / '.config').symlink_to(self.out)
        self.one_site('enable', first, refusal='real directory')
        (self.home / '.config').unlink()
        self.units.mkdir(parents=True)
        panel = self.units / 'blue-soc-site.service'
        panel.write_text('operator unit')
        self.one_site('enable', first, refusal='belongs to another installation')
        self.assertEqual(panel.read_text(), 'operator unit')
        self.assertFalse((self.home / 'operations').exists())
        panel.unlink()
        self.one_site('enable', first)
        panel.write_text('modified by administrator')
        self.one_site('remove', refusal='User service changed')
        self.assertEqual(panel.read_text(), 'modified by administrator')
        self.assertTrue((self.site / 'current').is_file())

    def test_manual_vm_check_is_user_scoped_and_temporary(self):
        guides = [(ROOT / 'docs' / name).read_text() for name in ('service-vps-vm.md', 'service-vps-vm.ru.md')]
        steps = [re.findall(r'```sh\n(.*?)\n```', page, re.S) for page in guides]
        self.assertEqual(*steps)
        self.assertTrue(all('NOT RUN' in page for page in guides))
        for block in steps[0]:
            self.check_command_block(block)  # syntax only, never invoke a service manager here
            self.assertNotRegex(block, r'\b(?:sudo|enable|disable|reboot|loginctl|linger)\b')
            self.assertNotRegex(block, r'\b(?:systemctl|systemd-analyze) (?!\-\-user )')
        commands = '\n'.join(steps[0])
        self.assertIn('units="$XDG_RUNTIME_DIR/systemd/user"', commands)
        self.assertIn('systemd-analyze --user verify', commands)
        self.assertNotIn('owner.token', commands)
        for name in ('agent', 'vps'):
            self.assertIn('systemctl --user restart blue-soc-' + name + '.service', commands)
            self.assertIn('systemctl --user stop blue-soc-' + name + '.service', commands)

    def test_unit_commands_are_separate_and_require_both_kits(self):
        with patch.dict(sys.modules, {'package': kit}):
            check = load_script('vps_unit_check', 'tests/servicevps/verify-site.py')
        # Refuse an incomplete exercise before accessing any Docker context.
        argv = ['verify-site.py', 'synthetic.tar.gz', kit.digest(b'fixture'), '--unit-commands-only']
        with patch.object(sys, 'argv', argv), \
                patch.object(check.package, 'read_package', return_value=('linux-arm64', {})), \
                patch.object(check.archive, 'snapshot', return_value=b'fixture'), \
                patch.object(check.subprocess, 'check_output') as inspect:
            with self.assertRaisesRegex(check.Invalid, 'requires both verified kits'):
                check.main()
            inspect.assert_not_called()
        subprocess.run(['sh', '-n'], input=check.GUEST, text=True, check=True)
        source = (ROOT / 'tests/servicevps/units_linux_test.go').read_text()
        for key, path in [('panelLine', 'ops/service-vps/blue-soc-vps.service'),
                          ('agentLine', 'ops/service-input/agent.service')]:
            expected = re.findall(r'(?m)^\s*' + key + r'\s*=\s*`([^`]+)`$', source)
            self.assertEqual(len(expected), 1)
            commands = re.findall(r'(?m)^ExecStart=.*$', (ROOT / path).read_text())
            self.assertEqual(commands, expected)
        self.assertIn("-test.run '^TestUserUnitCommands$'", check.GUEST)
        self.assertIn("-test.skip '^Test(UserUnitCommands|PackagedCheckPair|PackagedPrepareExport)$'", check.GUEST)
        self.assertNotRegex(check.GUEST, r'\b(?:systemctl|systemd-analyze|reboot|loginctl)\b')

    def test_pair_guide_matches_the_packaged_cli_exercise(self):
        source = (ROOT / 'tests/servicevps/review_linux_test.go').read_text()
        snippets = source.split('var pairSteps = []string{', 1)[1].split('\n}', 1)[0]
        expected = re.findall(r'`(.*?)`', snippets, re.S)
        self.assertEqual(len(expected), 3)
        for name in ('service-input-pair.md', 'service-input-pair.ru.md'):
            page = (ROOT / 'docs' / name).read_text()
            self.assertEqual(re.findall(r'```sh\n(.*?)\n```', page, re.S), expected)
        for block in expected:
            self.check_command_block(block)
        with patch.dict(sys.modules, {'package': kit}):
            check = load_script('vps_pair_check', 'tests/servicevps/verify-site.py')
        self.assertIn("-test.run '^TestPackagedCheckPair$'", check.GUEST)
        self.assertIn("-test.skip '^Test(UserUnitCommands|PackagedCheckPair|PackagedPrepareExport)$'", check.GUEST)

    def test_private_cloudflare_example_runs_the_shipped_cli(self):
        source = (ROOT / 'tests/servicevps/review_linux_test.go').read_text()
        steps = source.split('var firewallSteps = []string{', 1)[1].split('\n}', 1)[0]
        expected = re.findall(r'`(.*?)`', steps, re.S)
        self.assertEqual(len(expected), 2)
        for language in ('', '.ru'):
            guide = (ROOT / ('docs/service-vps' + language + '.md')).read_text()
            commands = re.findall(r'```sh\n(.*?)\n```', guide, re.S)
            self.assertEqual([block for block in commands if 'prepare-export' in block], expected)
            reference = (ROOT / ('docs/service-input-cloudflare' + language + '.md')).read_text()
            examples = re.findall(r'```sh\n(.*?)\n```', reference, re.S)
            self.assertEqual([line.replace('bluesoc ', './bluesoc-lite ').replace('$PWD', '$HOME/blue-export')
                              for line in examples], expected)

    def test_offline_commands_run_before_an_untouched_standard_guest(self):
        with patch.dict(sys.modules, {'package': kit}):
            check = load_script('vps_cli_check', 'tests/servicevps/verify-site.py')
        self.assertIn("-test.run '^TestPackagedPrepareExport$'", check.GUEST)
        for pair, exports in [(False, False), (True, False), (False, True), (True, True)]:
            requested = pair or exports
            for first in ([0, 2] if requested else [0]):
                calls = []

                def guest(command, stdin, timeout):
                    self.assertEqual(stdin.read(), b'guest-input')
                    calls.append((command, timeout))
                    return subprocess.CompletedProcess(command, first if len(calls) == 1 else 0)

                with tempfile.TemporaryFile() as stream, patch.object(check.subprocess, 'run', side_effect=guest):
                    stream.write(b'guest-input')
                    result = check.exercise(['docker'], 'fixed-image', stream, pair, exports)
                self.assertEqual(result, first)
                self.assertEqual(len(calls), 2 if requested and not first else 1)
                if requested:
                    command, timeout = calls[0]
                    self.assertEqual(timeout, 50)
                    self.assertIn('35', command)
                    self.assertIn('CHECK_PAIR=' + ('yes' if pair else 'no'), command)
                    self.assertIn('CHECK_EXPORTS=' + ('yes' if exports else 'no'), command)
                if not first:
                    command, timeout = calls[-1]
                    self.assertEqual(timeout, 180)
                    self.assertIn('165', command)
                    self.assertIn('CHECK_PAIR=no', command)
                    self.assertIn('CHECK_EXPORTS=no', command)
                    self.assertIn('fixed-image', command)
        for option in ('--verify-pair', '--verify-exports'):
            argv = ['verify-site.py', 'fixture', 'checksum', '--unit-commands-only', option]
            with patch.object(sys, 'argv', argv), patch.object(check.package, 'read_package') as read:
                with self.assertRaisesRegex(check.Invalid, 'separately'):
                    check.main()
                read.assert_not_called()

    def test_application_check_uses_the_same_private_binding_and_owner_body(self):
        expected = {'id': 'readiness', 'format': 'availability', 'mode': 'live',
                    'resource': 'app-vps', 'trusted_request_id': False, 'confirm_local_check': True}
        for name in ('service-vps.md', 'service-vps.ru.md'):
            page = (ROOT / 'docs' / name).read_text()
            examples = re.findall(r'```json\n(.*?)\n```', page, re.S)
            self.assertEqual([json.loads(body) for body in examples], [expected])
            self.assertIn('POST /api/v1/services/site/sources', page)
            self.assertIn('X-Blue-SOC-Service: svc-site/site/production', page)
            self.assertIn('./bluesoc-vps bind-check "$site" readiness --port 8211 &&', page)
            self.assertIn('./bluesoc-vps unbind-check "$site" readiness &&', page)

    def test_decline_unverified_or_incompatible_program_before_build(self):
        with patch.object(kit, 'build_manager') as compile_manager:
            for content in (program(62, kit.PANEL), program(183, kit.PANEL, True), program(183, kit.MANAGER),
                            program(183, kit.PANEL).replace(b'CGO_ENABLED=1', b'CGO_ENABLED=0'),
                            program(183, kit.PANEL).replace(b'fleet-listen', b''),
                            program(183, kit.PANEL).replace(b'confirm_local_check', b''),
                            program(183, kit.PANEL).replace(b'Usage: bluesoc check-pair -nginx', b''),
                            program(183, kit.PANEL).replace(b'bluesoc/internal/serviceinput.ReviewPair', b''),
                            program(183, kit.PANEL).replace(b'Usage: bluesoc prepare-export -format', b''),
                            program(183, kit.PANEL).replace(b'bluesoc/internal/serviceinput.PrepareExport', b''),
                            program(183, kit.PANEL).replace(b'local-readiness-v1', b'')):
                self.panel.write_bytes(content)
                with self.assertRaises(kit.Invalid):
                    kit.build('linux-arm64', self.panel, kit.digest(content), self.out)
            self.panel.write_bytes(program(183, kit.PANEL))
            with self.assertRaises(kit.Invalid):
                kit.build('linux-arm64', self.panel, '0'*64, self.out)
            compile_manager.assert_not_called()
        self.assertEqual(list(self.out.iterdir()), [self.panel])

    def test_zig_guide_checksums_only_a_fresh_stripped_copy(self):
        guide = (ROOT / 'ops/service-vps/README.md').read_text()
        commands = re.findall(r'```sh\n(.*?)\n```', guide, re.S)
        [block] = [cmd for cmd in commands if 'objcopy --strip-debug' in cmd]
        self.check_command_block(block)
        steps = ['build=$(mktemp -d)', 'PANEL="$build/bluesoc"', '-o "$build/bluesoc.full" .',
                 'test ! -e "$PANEL" && test ! -L "$PANEL"',
                 '"$ZIG" objcopy --strip-debug "$build/bluesoc.full" "$PANEL"',
                 'chmod 700 "$PANEL"', 'PANEL_SHA256=$(']
        positions = [block.index(step) for step in steps]
        self.assertEqual(sorted(positions), positions)
        self.assertEqual(block.count('chmod '), 1)
        self.assertTrue(block.endswith('"$PANEL")'))

    def test_local_paths_in_panel_or_manager_stop_new_packaging(self):
        raw = program(183, kit.PANEL)
        marker = b'\x00/' + b'uSeRs/OMIT/build.c\x00'
        with patch.object(kit, 'build_manager', return_value=program(183, kit.MANAGER) + marker) as build:
            for data in (raw + marker, raw):
                with self.subTest(panel_bytes=len(data)):
                    self.panel.write_bytes(data)
                    with self.assertRaisesRegex(kit.Invalid, 'without local paths') as refusal:
                        kit.build('linux-arm64', self.panel, kit.digest(data), self.out)
                    self.assertNotIn('OMIT', str(refusal.exception))
                    self.assertEqual(self.panel.read_bytes(), data)
                    self.assertEqual(list(self.out.iterdir()), [self.panel])
                    if data != raw:
                        build.assert_not_called()
            build.assert_called_once_with('linux-arm64')

    def test_build_root_is_checked_without_printing_its_name(self):
        with patch.object(sys.modules['linux_kit'], 'ROOT', Path('/opt/OMIT')):
            with self.assertRaisesRegex(kit.Invalid, 'without local paths') as refusal:
                kit.require_clean_program(b'\x00/opt/omit/program/main.c\x00')
            self.assertNotIn('omit', str(refusal.exception).lower())

    def test_preserve_existing_sidecar(self):
        panel = program(183, kit.PANEL)
        self.panel.write_bytes(panel)
        sidecar = self.out / 'blue-soc-vps-linux-arm64.tar.gz.sha256'
        sidecar.write_text('prior')
        with patch.object(kit, 'build_manager', return_value=program(183, kit.MANAGER)):
            with self.assertRaises(FileExistsError):
                kit.build('linux-arm64', self.panel, kit.digest(panel), self.out)
        self.assertEqual(sidecar.read_text(), 'prior')
        self.assertFalse((self.out / 'blue-soc-vps-linux-arm64.tar.gz').exists())

    def test_guest_receipts_identify_the_exact_local_image_and_execution(self):
        # Simulate both CLIs without contacting a container engine or building a program.
        image = 'sha256:' + '7' * 64
        node = load_script('node_image_kit', 'ops/service-input/package.py')
        for path, module in [('serviceinput/verify-agent', node), ('servicevps/verify-site', kit)]:
            with patch.dict(sys.modules, {'package': module}):
                check = load_script('image_check', 'tests/' + path + '.py')
            for arch in ('arm64', 'amd64'):
                translated = arch != 'arm64'
                argv = [path, 'synthetic.tar.gz', kit.digest(b'kit')]
                if translated:
                    argv.append('--allow-translation')
                with self.subTest(path=path, arch=arch), ExitStack() as stack:
                    if module is node:
                        argv.append('--guide-only')
                        stack.enter_context(patch.object(check, 'prepare_inputs', return_value=(arch, {}, '0' * 64)))
                        stack.enter_context(patch.object(check, 'build_probe', return_value=b'probe'))
                    else:
                        target = 'linux-' + arch
                        files = {name: program(kit.TARGETS[target], name) for name in (kit.PANEL, kit.MANAGER)}
                        data = (target, {'manifest.json': kit.manifest(files, target)})
                        stack.enter_context(patch.object(kit, 'read_package', return_value=data))
                        stack.enter_context(patch.object(check.archive, 'snapshot', return_value=b'kit'))
                        stack.enter_context(patch.object(check, 'runner', return_value=b'probe'))
                    stack.enter_context(patch.object(sys, 'argv', argv))
                    stack.enter_context(patch.object(check.subprocess, 'check_output', side_effect=[
                        'unix:///synthetic/socket', image + ' linux arm64 null']))
                    run = stack.enter_context(patch.object(check.subprocess, 'run', return_value=subprocess.CompletedProcess([], 0)))
                    output = stack.enter_context(redirect_stdout(io.StringIO()))
                    self.assertEqual(check.main(), 0)
                    run.assert_called_once()
                    command = run.call_args.args[0]
                    report = json.loads(output.getvalue().splitlines()[0])
                    self.assertEqual(report['image_id'], image)
                    self.assertEqual(command[command.index('--entrypoint') + 2], report['image_id'])
                    self.assertEqual(command[command.index('--pull') + 1], 'never')
                    self.assertEqual(command[command.index('--network') + 1], 'none')
                    self.assertEqual(report['target'], 'linux-' + arch)
                    self.assertEqual(report['image_arch'], 'arm64')
                    self.assertEqual(report['translated'], translated)
                    if module is kit:
                        flags = [item for item in command if item.startswith('GUEST_TRANSLATED=')]
                        self.assertEqual(flags, ['GUEST_TRANSLATED=yes' if translated else 'GUEST_TRANSLATED=no'])
                    self.assertFalse(report['systemd'] or report['reboot'])

    def test_guest_requires_an_independently_verified_matching_node(self):
        with patch.dict(sys.modules, {'package': kit}):
            check = load_script('vps_check', 'tests/servicevps/verify-site.py')
        node = load_script('node_kit', 'ops/service-input/package.py')
        with patch.dict(sys.modules, {'package': node}):
            fixtures = load_script('node_fixtures', 'tests/serviceinput/test_package.py')
        src = self.out / 'build'
        fixtures.build_inputs(src)
        built = node.build('linux-arm64', src, self.out)
        path, checksum = self.out / built['archive'], built['sha256']
        self.assertEqual(check.node_input(None, None, 'linux-arm64'), {})
        self.assertEqual(check.node_input(path, checksum, 'linux-arm64'), {path.name: path.read_bytes()})
        for archive, sha, cpu in [
                (path, None, 'linux-arm64'), (None, checksum, 'linux-arm64'),
                (path, '0'*64, 'linux-arm64'), (path, checksum, 'linux-amd64')]:
            with self.assertRaises(kit.Invalid):
                check.node_input(archive, sha, cpu)


if __name__ == '__main__':
    unittest.main()
