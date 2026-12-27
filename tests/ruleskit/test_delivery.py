"""Optional full-folder check with BLUE_SOC_TRIAL and BLUE_SOC_TRIAL_SHA256."""

import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest
import zipfile


SCRIPT = Path(__file__).resolve().parents[2] / 'ops/rules-kit/verify_delivery.py'
spec = importlib.util.spec_from_file_location('delivery', SCRIPT)
delivery = importlib.util.module_from_spec(spec)
spec.loader.exec_module(delivery)
STAMP = b'a' * 40 + b'\n'


def sha(raw):
    return hashlib.sha256(raw).hexdigest()


def index(files):
    return ''.join(f'{sha(data)}  {name}\n' for name, data in sorted(files.items())).encode()


def package(prefix, names, stamp=STAMP, stale=False):
    files = {name: b'fixture' for name in names}
    files['SOURCE_REVISION'] = stamp
    if prefix:
        files['SHA256SUMS'] = index(files)
    if stale:
        files[names[0]] = b'changed'
    buffer = io.BytesIO()
    if prefix == 'app/':
        with zipfile.ZipFile(buffer, 'w') as archive:
            for name, raw in files.items():
                archive.writestr(prefix + name, raw)
    else:
        with tarfile.open(fileobj=buffer, mode='w:gz') as archive:
            for name, raw in files.items():
                item = tarfile.TarInfo(prefix + name)
                item.size, item.mode = len(raw), 0o755
                archive.addfile(item, io.BytesIO(raw))
    return buffer.getvalue()


def run(folder, trusted, *args):
    return subprocess.run([sys.executable, '-I', '-B', SCRIPT, folder, trusted, *args],
                          capture_output=True, text=True, timeout=60)


class DeliveryTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix='Local kit ')
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name) / 'Delivery'
        self.files = {'SOURCE_REVISION': STAMP, 'try.sh': b'#!/bin/sh\nexit 7\n',
                      'docs/Trial_RU-2.md': b'notes', 'Demo.mp4': b'local preview'}
        for name in delivery.PAIRS:
            self.files[name] = b'synthetic archive'
        self.files[delivery.RULES] = package('blue-soc-rules-examples/',
                                             ['suites/checkout.yaml', 'suites/third-export.yaml'])
        for folder, names in delivery.KITS.items():
            for name in names:
                self.files[folder + '/' + name] = STAMP if name == 'SOURCE_REVISION' else b'fixture'
        self.files[delivery.WINDOWS] = package('app/', ['bluesoc.exe'])
        self.tar = 'lite/linux-arm64/blue-soc-lite-linux-arm64.tar.gz'
        for target in delivery.POSIX:
            self.files[f'lite/{target}/blue-soc-lite-{target}.tar.gz'] = package('', ['bin/bluesoc'])
        self.refresh()

    def refresh(self):
        for folder, names in delivery.KITS.items():
            data = {name: self.files[folder + '/' + name] for name in names}
            self.files[folder + '/SHA256SUMS'] = index(data)
        for name in delivery.PAIRS:
            self.files[name + '.sha256'] = index({Path(name).name: self.files[name]})

    def write(self):
        for name, data in self.files.items():
            path = self.root / name
            path.parent.mkdir(exist_ok=True, parents=True)
            path.write_bytes(data)
        raw = index(self.files)
        (self.root / 'SHA256SUMS').write_bytes(raw)
        return sha(raw)

    def test_cli_and_external_pins(self):
        trusted = self.write()
        result = run(self.root, trusted.upper(), '--revision', 'a' * 40, '--json')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout), dict(status='pass', revision='a' * 40,
                                                         files=51, manifest_sha256=trusted))
        bad = run(self.root, 'b' * 64, '--json')
        self.assertEqual((bad.returncode, json.loads(bad.stdout)['status']), (2, 'error'))
        self.assertEqual(run(self.root, trusted, '--revision', 'b' * 40).returncode, 2)

    def test_incomplete_or_changed_directory(self):
        trusted = self.write()
        extra = self.root / 'notes.md'
        extra.write_bytes(b'not in the index')
        with self.assertRaisesRegex(delivery.Invalid, 'unlisted'):
            delivery.verify(self.root, trusted)
        extra.unlink()
        (self.root / 'try.sh').write_bytes(b'changed')
        with self.assertRaisesRegex(delivery.Invalid, 'Checksum mismatch'):
            delivery.verify(self.root, trusted)
        del self.files['try.sh']
        (self.root / 'try.sh').unlink()
        with self.assertRaisesRegex(delivery.Invalid, 'required'):
            delivery.verify(self.root, self.write())

    def test_refuses_links(self):
        trusted = self.write()
        video = self.root / 'Demo.mp4'
        video.unlink()
        try:
            video.symlink_to('try.sh')
        except OSError:
            self.skipTest('Creating symbolic links is unavailable')
        with self.assertRaisesRegex(delivery.Invalid, 'without links'):
            delivery.verify(self.root, trusted)

    def test_ambiguous_names(self):
        for names in (['../parent'], ['C:/p'], ['name.'], ['AUX.txt'], ['a\\b'], ['a', 'A'], ['a', 'a']):
            raw = b''.join(b'f' * 64 + b'  ' + name.encode() + b'\n' for name in names)
            with self.subTest(names=names), self.assertRaises(delivery.Invalid):
                delivery.parse_index(raw)

    def test_outer_hashes_alone_do_not_prove_consistency(self):
        wrong = b'b' * 40 + b'\n'
        original = self.files.copy()
        for name, data, reason in (
            (self.tar, package('', ['bin/bluesoc'], wrong), 'Revision'),
            ('lite/linux-amd64/SOURCE_REVISION', wrong, 'Revision'),
            (delivery.WINDOWS, package('app/', ['bluesoc.exe'], wrong), 'Revision'),
            (delivery.RULES, package('blue-soc-rules-examples/',
                                     ['suites/checkout.yaml', 'suites/third-export.yaml'], stale=True), 'Internal'),
            ('inbox/SHA256SUMS', index({'NOTICE': b'changed'}), 'Kit'),
            (delivery.RULES + '.sha256', index({'other.tar.gz': b'changed'}), 'Sidecar'),
        ):
            with self.subTest(name=name), self.assertRaisesRegex(delivery.Invalid, reason):
                self.files = original.copy()
                self.files[name] = data
                if not name.endswith(('SHA256SUMS', '.sha256')):
                    self.refresh()
                delivery.verify(self.root, self.write())

    @unittest.skipUnless(os.getenv('BLUE_SOC_TRIAL') and os.getenv('BLUE_SOC_TRIAL_SHA256'),
                         'set BLUE_SOC_TRIAL and BLUE_SOC_TRIAL_SHA256 for the local delivery')
    def test_reviewed_folder(self):
        folder = Path(os.environ['BLUE_SOC_TRIAL'])
        result = run(folder, os.environ['BLUE_SOC_TRIAL_SHA256'], '--json')
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(json.loads(result.stdout)['status'], 'pass')


if __name__ == '__main__':
    unittest.main()
