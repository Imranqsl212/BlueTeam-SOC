"""Checks for provenance, binary and archive handling. No guest launches here."""

import io
import json
from pathlib import Path
import sys
import tarfile
from tempfile import TemporaryDirectory
from unittest.mock import patch
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'ops' / 'protection'))
import kit

SHA = 'a' * 40

def passing():
    scope = {'sha': SHA, 'clean': True}
    checks = {f'A{n:02d}': {'status': 'PASS'} for n in range(1, 13)}
    checks['A08'].update(seconds=600, panelStopped=True, manual=True, activationCount=1, mode='observe')
    return {
        'profile': 'service-acceptance-v1', 'system': ['darwin', 'arm64'], 'status': 'PASS',
        'cleaned': True, 'source': {'start': scope, 'end': dict(scope)}, 'checks': checks,
        'seconds': 600, 'sha256': {key: 'c' * 64 for key in kit.PARTS},
    }

class TestLabKit(unittest.TestCase):
    def checked(self, data):
        return kit.proof(json.dumps(data).encode(), SHA)

    def test_preserve_trial_length_and_clean_revision(self):
        for seconds in (35, 600):
            good = passing()
            good['seconds'] = good['checks']['A08']['seconds'] = seconds
            self.assertEqual(self.checked(good), (seconds, good['sha256']))
        for path, change in [
            ('status', 'FAIL'), ('system', ['linux', 'arm64']), ('cleaned', False),
            ('seconds', 15), ('seconds', 600.0), ('checks.A08.activationCount', True), ('failures', ['error']), ('source.start.sha', 'f' * 40), ('source.end.clean', False),
            ('checks.A07.status', 'NOT RUN'), ('checks.A08.mode', 'active'),
            ('checks.A08.seconds', 35), ('checks.A08.manual', False),
            ('checks.A08.panelStopped', False), ('checks.A08.activationCount', 2),
            ('sha256.panel', 'G' * 64), ('sha256.collector', None),
        ]:
            with self.subTest(path=path):
                altered = passing()
                parent = altered
                *keys, leaf = path.split('.')
                for key in keys:
                    parent = parent[key]
                parent[leaf] = change
                with self.assertRaises(kit.pkg.Invalid):
                    self.checked(altered)

    def test_absent_or_duplicate_evidence(self):
        for section in ['system', 'sha256', 'checks', 'source', 'cleaned']:
            bad = passing()
            del bad[section]
            with self.assertRaises(kit.pkg.Invalid):
                self.checked(bad)
        bad = passing()
        del bad['checks']['A12']
        with self.assertRaises(kit.pkg.Invalid):
            self.checked(bad)
        raw = json.dumps(passing()).encode().replace(b'"cleaned": true', b'"cleaned": false, "cleaned": true')
        with self.assertRaises(kit.pkg.Invalid):
            kit.proof(raw, SHA)

    def test_guide_language_switch_does_not_require_a_checkout(self):
        for name, path, expected in [('README.md', 'docs/protection-lab.md', b'](README.ru.md)'),
                                     ('README.ru.md', 'docs/protection-lab.ru.md', b'](README.md)')]:
            raw = (ROOT / path).read_bytes()
            with patch.object(kit, 'committed', return_value=raw):
                contents = kit.guide(SHA, name, path)
            self.assertIn(expected, contents)
            self.assertNotIn(b'](protection-lab', contents)
            self.assertIn(b'./bin/blue-lab start', contents)
            self.assertIn(b'./bin/blue-lab stop', contents)

    def test_archive_has_fixed_programs_and_no_temporary_databases(self):
        self.assertEqual(set(kit.PARTS.values()), {'bluesoc', 'nginx', 'blue-lab-gateway', 'bluesoc-endpoint'})
        self.assertEqual(set(n for n in kit.GUIDES if n.startswith('bin/')), {'bin/blue-lab'})
        self.assertFalse(any('..' in Path(n).parts or n.startswith('/') for n in kit.GUIDES))
        files = {name: b'contents' for name in kit.GUIDES}
        files.update({'bin/' + name: b'program' for name in kit.PARTS.values()})
        with TemporaryDirectory() as directory:
            dest = Path(directory) / 'example.tar.gz'
            with dest.open('w+b') as output:
                result = kit.pkg.archive(output, kit.PREFIX, files, 1700000000)
            data = dest.read_bytes()
            self.assertEqual(result, {'sha256': kit.pkg.sha(data), 'bytes': len(data)})
            with tarfile.open(fileobj=io.BytesIO(data), mode='r:gz') as archive:
                members = archive.getmembers()
                expected = {kit.PREFIX + '/' + n for n in [*files, 'SHA256SUMS']}
                self.assertEqual({m.name for m in members}, expected)
                self.assertEqual(len(members), len(expected))
                for item in members:
                    self.assertTrue(item.isfile())
                    self.assertEqual(item.mode, 0o755 if '/bin/' in item.name else 0o644)

    def test_only_measured_programs_are_accepted(self):
        with TemporaryDirectory() as directory:
            file = Path(directory).resolve() / 'program'
            file.write_bytes(bytes.fromhex('cffaedfe0c0000010000000002000000') + b'\0' * 16)
            good = kit.pkg.sha(file.read_bytes())
            self.assertEqual(kit.pkg.binary(file, good, 'darwin'), file.read_bytes())
            with self.assertRaises(kit.pkg.Invalid):
                kit.pkg.binary(file, good, 'linux')
            file.write_bytes(file.read_bytes() + b'changed')
            with self.assertRaises(kit.pkg.Invalid):
                kit.pkg.binary(file, good, 'darwin')

if __name__ == '__main__':
    unittest.main()
