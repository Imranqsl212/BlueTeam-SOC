"""Offline assembly with synthetic kits and a read-only Git stand-in."""

from contextlib import redirect_stdout
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch


HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE), str(HERE.parents[1] / 'ops/rules-kit')]
import assemble_delivery as build
from test_delivery import STAMP, index, package, sha

verify = build.delivery
SCRIPT = b'#!/bin/sh\nexit 7\n'


def kits():
    files = {name: b'fixture' for name in verify.required_paths() - {'try.sh', verify.REVISION}}
    for target in verify.POSIX:
        folder = 'lite/' + target
        files[f'{folder}/blue-soc-lite-{target}.tar.gz'] = package('', ['bin/bluesoc'])
        files[folder + '/SOURCE_REVISION'] = STAMP
    files[verify.WINDOWS] = package('app/', ['bluesoc.exe'])
    files[verify.RULES] = package('blue-soc-rules-examples/', ['suites/checkout.yaml', 'suites/third-export.yaml'])
    for folder, names in verify.KITS.items():
        files[folder + '/SHA256SUMS'] = index({name: files[folder + '/' + name] for name in names})
    for name in verify.PAIRS:
        files[name + '.sha256'] = index({Path(name).name: files[name]})
    return files


class AssemblyTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix='Assembly trial ')
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name).resolve()
        self.kits = root / 'Reviewed kits'
        self.out = root / 'New folder'
        self.inputs = kits()
        self.assertEqual(len(self.inputs), 47)
        self.pin = sha(index(self.inputs))
        for name, data in self.inputs.items():
            path = self.kits / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data)
        self.command = 'inbox/blue-inbox-linux-arm64'
        (self.kits / self.command).chmod(0o700)
        self.source = root / 'Selected document'
        self.source.write_bytes(b'notes')
        self.launcher = root / 'ops/rules-kit/try.sh'
        self.launcher.parent.mkdir(parents=True)
        self.launcher.write_bytes(SCRIPT)
        self.status = b''
        self.prefix = b'\n'
        self.revision = STAMP

        def git(*args):
            self.assertEqual(args[:2], ('-C', str(root)))
            if args[2:] == ('rev-parse', '--show-prefix'):
                return self.prefix
            return {'status': self.status, 'rev-parse': self.revision, 'cat-file': SCRIPT}[args[2]]

        for change in (patch.object(build, 'ROOT', root), patch.object(build.portable, 'git', git)):
            change.start()
            self.addCleanup(change.stop)

    def test_only_kits_and_checkout_files_by_default(self):
        result = build.assemble(self.kits, self.pin.upper(), self.out)
        expected = index({**self.inputs, 'SOURCE_REVISION': STAMP, 'try.sh': SCRIPT})
        self.assertEqual(result['files'], 49)
        self.assertEqual(result['manifest_sha256'], sha(expected))
        self.assertEqual((self.out / 'SHA256SUMS').read_bytes(), expected)
        self.assertFalse((self.out / self.source.name).exists())

    def test_same_index_with_different_destinations_and_attachment_order(self):
        video = self.source.with_name('Local video')
        video.write_bytes(b'preview')
        attachments = [('docs/Trial_RU-2.md', self.source), ('Demo.mp4', video)]
        expected = index({**self.inputs, 'SOURCE_REVISION': STAMP, 'try.sh': SCRIPT,
                          'docs/Trial_RU-2.md': b'notes', 'Demo.mp4': b'preview'})
        for folder in (self.out, self.out.with_name('Second copy')):
            args = ['assemble_delivery.py', str(self.kits), self.pin, str(folder), '--json']
            for name, path in attachments:
                args.extend(('--include', name, str(path)))
            with patch.object(sys, 'argv', args), redirect_stdout(io.StringIO()) as output:
                self.assertEqual(build.main(), 0, output.getvalue())
            self.assertEqual(json.loads(output.getvalue()),
                             dict(status='pass', revision='a' * 40, files=51,
                                  manifest_sha256=sha(expected), inventory_sha256=self.pin))
            self.assertEqual((folder / 'SHA256SUMS').read_bytes(), expected)
            self.assertTrue(os.access(folder / self.command, os.X_OK))
            attachments.reverse()
        self.assertEqual({p.relative_to(self.kits).as_posix(): p.read_bytes()
                          for p in self.kits.rglob('*') if p.is_file()}, self.inputs)

    def test_bad_pins_stamps_and_kit_layout_leave_no_output(self):
        with self.assertRaisesRegex(verify.Invalid, 'inventory'):
            build.assemble(self.kits, 'b' * 64, self.out)
        self.revision = b'b' * 40 + b'\n'
        with self.assertRaisesRegex(verify.Invalid, 'Revision mismatch'):
            build.assemble(self.kits, self.pin, self.out)
        self.revision = STAMP
        extra = self.kits / 'lite/Unexpected'
        extra.mkdir()
        with self.assertRaisesRegex(verify.Invalid, 'unlisted'):
            build.assemble(self.kits, self.pin, self.out)
        extra.rmdir()
        (self.kits / self.command).unlink()
        with self.assertRaisesRegex(verify.Invalid, 'Missing'):
            build.assemble(self.kits, self.pin, self.out)
        self.assertFalse(self.out.exists())

    def test_clean_checkout_and_matching_launcher_required(self):
        self.prefix = b'ignored/subfolder/\n'
        with self.assertRaisesRegex(verify.Invalid, 'own Git checkout'):
            build.assemble(self.kits, self.pin, self.out)
        self.prefix = b'\n'
        self.status = b'?? untracked\n'
        with self.assertRaisesRegex(verify.Invalid, 'clean checkout'):
            build.assemble(self.kits, self.pin, self.out)
        self.status = b''
        self.launcher.write_bytes(b'changed')
        with self.assertRaisesRegex(verify.Invalid, 'launcher'):
            build.assemble(self.kits, self.pin, self.out)
        self.assertFalse(self.out.exists())

    def test_destination_and_names_cannot_replace_files(self):
        for names in (['../escape'], ['TRY.SH'], ['SHA256SUMS'], [self.command],
                      ['guide', 'Guide'], ['Docs/a', 'docs/b']):
            with self.subTest(names=names), self.assertRaises(verify.Invalid):
                build.assemble(self.kits, self.pin, self.out, [(name, self.source) for name in names])
            self.assertFalse(self.out.exists())
        with self.assertRaisesRegex(verify.Invalid, 'outside'):
            build.assemble(self.kits, self.pin, self.kits / 'lite/output')
        self.out.mkdir()
        for path in (self.source, self.out):
            with self.assertRaises(FileExistsError):
                build.assemble(self.kits, self.pin, path)
        self.assertEqual(self.source.read_bytes(), b'notes')
        self.assertEqual(list(self.out.iterdir()), [])

    def test_links_and_directory_attachments_are_rejected(self):
        alias = self.out.with_name('alias')
        alias.symlink_to(self.source)
        for path in (alias, self.kits):
            with self.assertRaisesRegex(verify.Invalid, 'ordinary'):
                build.assemble(self.kits, self.pin, self.out, [('attachment', path)])
        linked = self.out.with_name('Linked folder')
        linked.symlink_to(self.kits)
        with self.assertRaises(OSError):
            build.assemble(self.kits, self.pin, self.out, [('attachment', linked / self.command)])
        item = self.kits / self.command
        item.unlink()
        os.link(self.source, item)
        with self.assertRaisesRegex(verify.Invalid, 'ordinary'):
            build.assemble(self.kits, self.pin, self.out)
        self.assertFalse(self.out.exists())


if __name__ == '__main__':
    unittest.main()
