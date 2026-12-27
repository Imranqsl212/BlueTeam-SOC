"""Offline rules companion. Set BLUE_SOC_RULES_CLI for the native CLI test."""

import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch


ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('rules_kit', ROOT / 'ops/rules-kit/package.py')
kit = importlib.util.module_from_spec(spec)
spec.loader.exec_module(kit)


class RulesKitTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        # The offline Linux runner receives a source snapshot without .git.
        # Exercise the real committed-blob reader in a private, local repository.
        repo = tempfile.TemporaryDirectory(prefix='rules fixture ')
        cls.addClassCleanup(repo.cleanup)
        root = Path(repo.name).resolve()
        for name in kit.MATERIALS.values():
            (root / name).parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(ROOT / name, root / name)

        def git(*args):
            return kit.portable.git('-C', str(root), *args)

        git('init', '--quiet', '--template=')
        git('add', '--', *kit.MATERIALS.values())
        git('-c', 'user.name=Test', '-c', 'user.email=fixture@example.invalid',
            'commit', '--quiet', '-m', 'Synthetic rule examples')
        cls.revision = git('rev-parse', 'HEAD').decode('ascii').strip()
        # A later worktree edit must never be included in the companion.
        (root / 'tests/rules/checkout.yaml').write_text('local change\n')
        change = patch.object(kit, 'ROOT', root)
        change.start()
        cls.addClassCleanup(change.stop)

    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix='rule kit ')
        self.addCleanup(temp.cleanup)
        self.out = Path(temp.name).resolve()
        self.path = self.out / 'blue-soc-rules-examples.tar.gz'

    def test_same_committed_revision_same_bytes_and_only_reviewed_assets(self):
        other = self.out / 'second'
        other.mkdir()
        materials = kit.committed()
        self.assertEqual(materials['SOURCE_REVISION'], (self.revision + '\n').encode('ascii'))
        self.assertEqual(materials['suites/checkout.yaml'], (ROOT / 'tests/rules/checkout.yaml').read_bytes())
        with patch.object(kit, 'committed', return_value=materials.copy()):
            one = kit.build(self.out)
        with patch.object(kit, 'committed', return_value=materials.copy()):
            two = kit.build(other)
        self.assertEqual(one, two)
        self.assertEqual(self.path.read_bytes(), (other / one['archive']).read_bytes())
        self.assertEqual(Path(str(self.path) + '.sha256').read_text(), f"{one['sha256']}  {self.path.name}\n")
        _, files = kit.read_package(self.path, one['sha256'])
        self.assertEqual(kit.metadata(files, one['sha256']), one)
        self.assertEqual(set(files), {'LICENSE', 'NOTICE', 'README.md', 'README.ru.md', 'MATRIX.md',
                                      'suites/checkout.yaml', 'suites/third-export.yaml', 'samples/events.jsonl',
                                      'samples/rule-b.yml', 'SHA256SUMS', 'SOURCE_REVISION'})
        for name in ('suites/checkout.yaml', 'suites/third-export.yaml', 'samples/events.jsonl', 'samples/rule-b.yml'):
            self.assertEqual(files[name], materials[name])
        self.assertIn(kit.digest(files['samples/events.jsonl']).encode(), files['suites/third-export.yaml'])
        self.assertEqual(files['SOURCE_REVISION'].decode().strip(), one['revision'])

    def test_guides_have_the_same_offline_commands_and_local_links(self):
        files = kit.materials()
        common = []
        for name in ('README.md', 'README.ru.md'):
            text = files[name].decode()
            self.assertNotRegex(text, r'tests/rules|testdata/|make build|node tests/|\.work/')
            for link in re.findall(r'\]\(([^)]+)\)', text):
                self.assertIn(link, files)
            blocks = re.findall(r'```sh\n(.*?)\n```', text, flags=re.S)
            self.assertEqual(len(blocks), 5)
            common.append(blocks)
            for block in blocks:
                subprocess.run(['sh', '-n'], input=block, text=True, check=True, timeout=5)
            self.assertIn('$HOME/.blue-soc/app/bin/bluesoc', blocks[1])
            self.assertIn('bluesoc-lite', blocks[2])
            self.assertIn('"$cli" rules test --suite suites --format json', blocks[3])
            self.assertIn('"$cli" rules test --bundle reviewed-case.json --reviewed --format json', blocks[4])
            self.assertNotIn('reviewed-case.json', files)
        self.assertEqual(*common)

    def test_refuses_existing_outputs_linked_directories_and_changed_bytes(self):
        sidecar = Path(str(self.path) + '.sha256')
        sidecar.write_bytes(b'keep')
        with self.assertRaises(FileExistsError):
            kit.build(self.out)
        self.assertEqual(sidecar.read_bytes(), b'keep')
        self.assertFalse(self.path.exists())
        linked = self.out / 'linked'
        linked.symlink_to(self.out)
        with self.assertRaises(kit.Invalid):
            kit.build(linked)
        sidecar.unlink()
        result = kit.build(self.out)
        with self.assertRaises(FileExistsError):
            kit.build(self.out)
        raw = self.path.read_bytes()
        self.assertEqual(kit.digest(raw), result['sha256'])
        with self.assertRaises(kit.Invalid):
            kit.read_package(self.path, 'b' * 64)
        self.path.write_bytes(raw + raw)
        with self.assertRaises(kit.Invalid):
            kit.read_package(self.path, kit.digest(raw + raw))
        files = kit.materials()
        files['suites/checkout.yaml'] += b'\n'
        with self.path.open('wb') as f:
            kit.archive.write_archive(f, kit.PREFIX, files, False)
        with self.assertRaises(kit.Invalid):
            kit.read_package(self.path, kit.digest(self.path.read_bytes()))

    @unittest.skipUnless(os.getenv('BLUE_SOC_RULES_CLI'), 'select a trusted native candidate to run the CLI')
    def test_native_candidate_without_checkout_or_running_console(self):
        result = kit.build(self.out)
        _, files = kit.read_package(self.path, result['sha256'])
        work = self.out / kit.PREFIX
        for name, data in files.items():
            path = work / name
            path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
            path.write_bytes(data)
        home = self.out / 'synthetic home'
        cli = home / '.blue-soc/app/bin/bluesoc'
        cli.parent.mkdir(mode=0o700, parents=True)
        shutil.copyfile(os.environ['BLUE_SOC_RULES_CLI'], cli)
        cli.chmod(0o700)

        def check(suite, code, status, *args):
            output = subprocess.run([cli, 'rules', 'test', '--suite', suite, '--format', 'json', *args],
                                    cwd=work, env={'HOME': str(home), 'LC_ALL': 'C'}, timeout=40, capture_output=True)
            self.assertEqual(output.returncode, code)
            self.assertFalse(output.stderr)
            reply = json.loads(output.stdout)
            self.assertEqual(reply['schema'], 'blue-soc-rules-result/1')
            self.assertEqual(reply['status'], status)
            return {s['name']: s for s in reply['suites']}

        good = check('suites', 0, 'pass')
        self.assertEqual(set(good), {'checkout', 'third-export'})
        for name, missed, field in [('third-export', 'e06', 'ParentImage'), ('checkout', 'cart-57', 'method')]:
            path = f'suites/{name}.yaml'
            self.assertEqual(good[name]['retained'], [missed])
            broken = check(path, 1, 'regression', '--variant', 'broken')[name]
            self.assertEqual(broken['missed'], [missed])
            self.assertEqual(broken['snapshot'], good[name]['snapshot'])
            self.assertTrue(any(c['id'] == missed and c['reason'] == f'Failed predicate on {field}.'
                                for c in broken['changes']))
        self.assertEqual(check('suites/missing.yaml', 2, 'error'), {})
        human = subprocess.run([cli, 'rules', 'test', '--suite', 'suites/third-export.yaml', '--variant', 'broken'],
                               cwd=work, env={'HOME': str(home), 'LC_ALL': 'C'}, timeout=40, capture_output=True)
        self.assertEqual(human.returncode, 1)
        self.assertIn(b'Missed required event "e06": Failed predicate on ParentImage.', human.stdout)
        restored = check('suites/third-export.yaml', 0, 'pass', '--rule', 'samples/rule-b.yml')
        self.assertEqual(restored['third-export'], good['third-export'])
        self.assertEqual(check('suites', 0, 'pass'), good)
        self.assertEqual([f for f in home.rglob('*') if f.is_file()], [cli])
        self.assertEqual({p.relative_to(work).as_posix(): p.read_bytes() for p in work.rglob('*') if p.is_file()},
                         files)


if __name__ == '__main__':
    unittest.main()
