"""Exercise the Linux service kit layout with inert, synthetic placeholders."""

from hashlib import sha256
import json
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'ops' / 'service-input'))
import package


def build_inputs(root, cpu=183, extra=None):
    root.mkdir()
    extra = extra or {}
    header = b'\x7fELF\x02\x01\x01' + bytes(9) + b'\x02\x00' + cpu.to_bytes(2, 'little') + bytes(44)
    agent = header + b'bluesoc/cmd/bluesoc-agent' + extra.get('bluesoc-agent', b'')
    endpoint = header + b'--process-scope' + extra.get('bluesoc-endpoint', b'')
    setup = header + b'bluesoc/cmd/bluesoc-setup' + agent + endpoint
    files = {name: name.encode() for name in package.archive.DOCS}
    files.update({
        'bluesoc-agent': agent, 'bluesoc-endpoint': endpoint,
        'bluesoc-setup': (setup + sha256(agent).hexdigest().encode() + sha256(endpoint).hexdigest().encode()
                          + extra.get('bluesoc-setup', b'')),
    })
    for name, data in files.items():
        (root / name).write_bytes(data)
    (root / 'SHA256SUMS').write_text(''.join(f'{sha256(files[n]).hexdigest()}  {n}\n' for n in sorted(files)))


class ServiceKitTest(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.root = Path(work.name).resolve()
        self.src, self.out = self.root / 'build', self.root / 'out'
        self.out.mkdir()

    def test_control_record_is_a_separate_opt_in(self):
        script = ROOT / 'tests' / 'serviceinput' / 'verify-agent.py'
        guest = re.search(r"GUEST = r'''(.*?)'''", script.read_text(), re.S).group(1)
        subprocess.run(['sh', '-n'], input=guest, text=True, check=True)
        command = [sys.executable, '-IB', str(script), str(self.src), '0' * 64, '--control-record-only']
        for extra in ([], ['--zig', 'absent', '--previous-setup', 'absent'],
                      ['--zig', 'absent', '--previous-sha256', '0' * 64]):
            with self.subTest(extra=extra):
                result = subprocess.run(command + extra, capture_output=True, text=True, timeout=5)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn('separate synthetic file check', result.stderr)

    def test_service_file_requires_separate_consent(self):
        script = ROOT / 'tests' / 'serviceinput' / 'verify-agent.py'
        command = [sys.executable, '-IB', str(script), str(self.src), '0' * 64, '--service-file-only']
        for extra in ([], ['--zig', 'absent', '--previous-setup', 'absent'],
                      ['--zig', 'absent', '--previous-sha256', '0' * 64],
                      ['--control-record-only'], ['--guide-only'], ['--watch-file', 'absent']):
            with self.subTest(extra=extra):
                result = subprocess.run(command + extra, capture_output=True, text=True, timeout=5)
                self.assertNotEqual(result.returncode, 0)
                self.assertRegex(result.stderr, 'separate service file check|not allowed with argument|unrecognized arguments')
        guest = re.search(r"GUEST = r'''(.*?)'''", script.read_text(), re.S).group(1)
        self.assertIn("-test.run '^TestCustomServiceFile$'", guest)
        self.assertIn("-test.run '^TestCustomControlRecord$'", guest)

    def test_guide_is_independent_of_other_exercises(self):
        script = ROOT / 'tests' / 'serviceinput' / 'verify-agent.py'
        command = [sys.executable, '-IB', str(script), str(self.src), '0' * 64, '--guide-only']
        for extra in ('--control-record-only', '--zig=absent', '--previous-setup=absent'):
            with self.subTest(extra=extra):
                result = subprocess.run(command + [extra], capture_output=True, text=True, timeout=5)
                self.assertNotEqual(result.returncode, 0)
                self.assertRegex(result.stderr, 'separate guide check|not allowed with argument')

    def test_archives_and_matching_guides(self):
        for target, cpu in package.TARGETS.items():
            source = self.src / target
            source.parent.mkdir(exist_ok=True)
            build_inputs(source, cpu)
            out = package.build(target, source, self.out)
            path = self.out / out['archive']
            self.assertEqual(out['sha256'], sha256(path.read_bytes()).hexdigest())
            selected, files = package.read_package(path, out['sha256'])
            self.assertEqual(selected, target)
            self.assertEqual(list(files), package.NAMES)
            info = json.loads(files['manifest.json'])
            self.assertFalse(info['automatic_collection_on_install'])
            self.assertEqual(info['service_profiles'], ['minimal', 'custom'])
            self.assertTrue(info['custom_export_required'])
            self.assertEqual(info['target'], target)
            self.assertIn(b'(README.ru.md)', files['README.md'])
            self.assertIn(b'(README.md)', files['README.ru.md'])
            subprocess.run(['sh', '-n'], input=files['bluesoc-service'], check=True)
            for guide in ('README', 'FLEET'):
                exercise = (ROOT / 'tests/serviceinput/guide_linux_test.go').read_bytes()
                group = b'agentSteps' if guide == 'README' else b'fleetSteps'
                literals = exercise.split(b'var ' + group + b' = []string{', 1)[1].split(b'\n}', 1)[0]
                steps = re.findall(rb'`(.*?)`', literals, re.S)
                pages = [files[guide + suffix] for suffix in ('.md', '.ru.md')]
                commands = [re.findall(rb'```sh\n(.*?)\n```', page, re.S) for page in pages]
                self.assertTrue(commands[0])
                self.assertEqual(*commands)
                self.assertEqual(commands[0], steps)
                for cmd in commands[0]:
                    for line in cmd.splitlines()[:-1]:
                        self.assertTrue(line.endswith(b' &&'), f'unguarded shell step: {line}')
                    if b'bluesoc-service review' in cmd:
                        self.assertNotIn(b'--allow-', cmd)
                    if b'bluesoc-service pause' in cmd:
                        self.assertNotIn(b'bluesoc-service resume', cmd)
                    if b'bluesoc-service start' in cmd:
                        self.assertNotIn(b'bluesoc-service restart', cmd)
                    subprocess.run(['sh', '-n'], input=cmd, check=True)
                configs = [re.findall(rb'```json\n(.*?)```', page, re.S) for page in pages]
                self.assertEqual(*configs)
                if guide == 'FLEET':
                    self.assertEqual(len(configs[0]), 1)
                    sample = json.loads(configs[0][0])
                    self.assertEqual(sample['workspaces'], ['svc-demo'])
                    self.assertEqual(sample['inputs'][0]['fleet']['units'], ['shop.service'])
                for page in pages:
                    for path in re.findall(rb'\]\(([^)]+\.md)\)', page):
                        self.assertIn(path.decode(), files)

    def test_decline_local_paths_in_each_program_before_writing(self):
        self.src.mkdir()
        for name, marker in [('bluesoc-agent', b'/' + b'UsErS/'),
                             ('bluesoc-endpoint', b'/pRivate/' + b'TmP/'),
                             ('bluesoc-setup', b'/' + b'HoMe/')]:
            with self.subTest(program=name):
                src = self.src / name
                build_inputs(src, extra={name: b'\x00' + marker + b'OMIT/source.c\x00'})
                before = (src / name).read_bytes()
                with self.assertRaisesRegex(package.Invalid, 'without local paths') as refusal:
                    package.build('linux-arm64', src, self.out)
                self.assertNotIn('OMIT', str(refusal.exception))
                self.assertEqual((src / name).read_bytes(), before)
                self.assertFalse(list(self.out.iterdir()))

    def test_build_paths_across_scan_windows_and_plain_words(self):
        padding = b'\x00' * ((1 << 20) - 3)
        for prefix in (b'/private/' + b'var/', b'/var/' + b'folders/', b'C:' + b'\\Users\\'):
            with self.assertRaisesRegex(package.Invalid, 'without local paths'):
                package.require_clean_program(padding + prefix + b'OMIT')
        package.require_clean_program(b'handle users and folders\x00' + padding + b'/tmpfile/hello')

    def test_same_inputs_produce_identical_kit_bytes(self):
        second = self.root / 'also'
        second.mkdir()
        build_inputs(self.src)
        a = package.build('linux-arm64', self.src, self.out)
        b = package.build('linux-arm64', self.src, second)
        self.assertEqual(a, b)
        self.assertEqual((self.out / a['archive']).read_bytes(), (second / b['archive']).read_bytes())

    def test_not_overwriting_existing_archive_or_sidecar(self):
        build_inputs(self.src)
        sidecar = self.out / 'blue-soc-node-linux-arm64.tar.gz.sha256'
        sidecar.write_text('previous')
        with self.assertRaises(FileExistsError):
            package.build('linux-arm64', self.src, self.out)
        self.assertEqual(list(self.out.iterdir()), [sidecar])
        self.assertEqual(sidecar.read_text(), 'previous')
        path = self.out / 'blue-soc-node-linux-arm64.tar.gz'
        path.write_text('previous archive')
        with self.assertRaises(FileExistsError):
            package.build('linux-arm64', self.src, self.out)
        self.assertEqual(path.read_text(), 'previous archive')

    def test_wrong_target_and_changed_pair(self):
        build_inputs(self.src)
        with self.assertRaises(package.Invalid):
            package.build('linux-amd64', self.src, self.out)
        endpoint = self.src / 'bluesoc-endpoint'
        prior = endpoint.read_bytes()
        endpoint.write_bytes(prior + b'changed')
        sums = self.src / 'SHA256SUMS'
        sums.write_text(sums.read_text().replace(sha256(prior).hexdigest(), sha256(endpoint.read_bytes()).hexdigest()))
        with self.assertRaises(package.Invalid):
            package.build('linux-arm64', self.src, self.out)
        self.assertFalse(list(self.out.iterdir()))

    def test_digest_and_layout_are_both_checked(self):
        build_inputs(self.src)
        out = package.build('linux-arm64', self.src, self.out)
        path = self.out / out['archive']
        with self.assertRaises(package.Invalid):
            package.read_package(path, '0'*64)
        raw = path.read_bytes()
        for invalid in (raw[:-1], raw + raw, raw + bytes(512), b'junk'):
            path.write_bytes(invalid)
            with self.assertRaises(package.Invalid):
                package.read_package(path, sha256(invalid).hexdigest())


if __name__ == '__main__':
    unittest.main()
