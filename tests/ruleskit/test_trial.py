"""Verify the offline launcher. BLUE_SOC_TRIAL selects a trusted, local delivery for the native test."""
import hashlib
import http.client
import io
import json
import os
from pathlib import Path
import re
import selectors
import shutil
import signal
import subprocess
import tarfile
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / 'ops' / 'rules-kit' / 'try.sh'


@unittest.skipUnless(os.name == 'posix', 'POSIX launcher')
class TrialTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix='Blue trial ')
        self.addCleanup(tmp.cleanup)
        self.work = Path(tmp.name).resolve()
        self.home = self.work / 'fresh home'
        self.home.mkdir(mode=0o700)
        self.env = dict(PATH='/usr/bin:/bin', HOME=str(self.home), LC_ALL='C')
        self.folder = self.work / 'delivery'
        self.folder.mkdir()
        shutil.copyfile(SCRIPT, self.folder / 'try.sh')

    def invoke(self, action, code):
        check = subprocess.run(['sh', self.folder / 'try.sh', action], cwd=self.work, env=self.env,
                               stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                               stdin=subprocess.DEVNULL, timeout=20, encoding='utf-8')
        self.assertEqual(check.returncode, code, check.stderr)
        return check

    def local_fixture(self):
        """Build just the native archive with a stand-in that records start arguments."""
        os_name = {'Darwin': 'darwin', 'Linux': 'linux'}.get(os.uname().sysname)
        arch = {'arm64': 'arm64', 'aarch64': 'arm64', 'x86_64': 'amd64'}.get(os.uname().machine)
        if not os_name or not arch:
            self.skipTest('No local trial for this platform')
        target = f'{os_name}-{arch}'
        revision = self.folder / 'SOURCE_REVISION'
        revision.write_bytes(b'a' * 40 + b'\n')
        archive = self.folder / 'lite' / target / f'blue-soc-lite-{target}.tar.gz'
        archive.parent.mkdir(parents=True)
        probe = b'''#!/bin/sh
set -eu
[ "$#" = 7 ] && [ "$1" = start ] && [ "$2" = -home ] && [ "$3" = "$PWD/data" ] &&
    [ "$4" = -port ] && [ "$5" = 0 ] && [ "$6" = -control ] && [ "$7" = ./stop.sock ] || exit 9
mkdir -p "$3"
echo started >> "$3/visits"
'''
        with tarfile.open(archive, 'w:gz') as tar:
            for name, data in [('SOURCE_REVISION', revision.read_bytes()), ('bin/bluesoc', probe)]:
                info = tarfile.TarInfo(name)
                info.mode = 0o755 if name == 'bin/bluesoc' else 0o644
                info.size = len(data)
                tar.addfile(info, io.BytesIO(data))
        (self.folder / 'SHA256SUMS').write_text(''.join(
            f'{hashlib.sha256(p.read_bytes()).hexdigest()}  {p.relative_to(self.folder)}\n'
            for p in (revision, archive)))
        return self.home / ('.blue-soc-trial-' + 'a' * 40)

    def test_start_reopens_only_its_private_profile(self):
        profile = self.local_fixture()
        existing = self.home / '.blue-soc'
        existing.mkdir(mode=0o700)
        (existing / 'keep').write_bytes(b'original')
        self.invoke('start', 0)
        marker = profile / 'TRIAL_REVISION'
        self.assertEqual(marker.read_bytes(), b'a' * 40 + b'\n')
        self.assertEqual(marker.stat().st_mode & 0o777, 0o600)
        self.assertEqual(profile.stat().st_mode & 0o777, 0o700)
        self.assertIn('not running', self.invoke('stop', 2).stderr)
        self.invoke('start', 0)
        self.assertEqual((profile / 'data' / 'visits').read_bytes(), b'started\nstarted\n')
        self.assertEqual((existing / 'keep').read_bytes(), b'original')
        self.assertEqual(set(self.home.iterdir()), {profile, existing})

    def test_refuse_unrecognized_profile_without_adopting_it(self):
        profile = self.local_fixture()
        profile.write_bytes(b'existing file')
        self.assertIn('No private trial', self.invoke('start', 2).stderr)
        self.assertEqual(profile.read_bytes(), b'existing file')
        profile.unlink()
        profile.mkdir(mode=0o700)
        self.assertIn('No matching private TRIAL_REVISION', self.invoke('start', 2).stderr)
        self.assertEqual(list(profile.iterdir()), [])
        (profile / 'keep').write_bytes(b'notes')
        marker = profile / 'TRIAL_REVISION'
        for action in ('start', 'stop'):
            self.assertIn('No matching private TRIAL_REVISION', self.invoke(action, 2).stderr)
        self.assertFalse(marker.exists())
        revision = self.folder / 'SOURCE_REVISION'
        revision.chmod(0o600)
        marker.symlink_to(revision)
        self.assertIn('No matching private TRIAL_REVISION', self.invoke('start', 2).stderr)
        self.assertTrue(marker.is_symlink())
        marker.unlink()
        for content, mode in ((b'b' * 40 + b'\n', 0o600), (b'a' * 40, 0o600), (b'a' * 40 + b'\n', 0o644)):
            marker.write_bytes(content)
            marker.chmod(mode)
            self.assertIn('No matching private TRIAL_REVISION', self.invoke('start', 2).stderr)
            self.assertEqual(marker.read_bytes(), content)
            self.assertEqual(marker.stat().st_mode & 0o777, mode)
        marker.chmod(0o600)
        profile.chmod(0o755)
        self.assertIn('private trial directory', self.invoke('start', 2).stderr)
        self.assertEqual(profile.stat().st_mode & 0o777, 0o755)
        self.assertEqual((profile / 'keep').read_bytes(), b'notes')
        self.assertEqual(set(profile.iterdir()), {marker, profile / 'keep'})
        self.assertEqual(list(self.home.iterdir()), [profile])

    def test_no_implicit_installation(self):
        for mode in ('--start', 'install', 'restart', ''):
            self.assertIn('Usage:', self.invoke(mode, 2).stderr)
        self.assertEqual(list(self.home.iterdir()), [])

    def test_refuse_missing_changed_or_ambiguous_inputs(self):
        self.assertIn('Missing local package', self.invoke('start', 2).stderr)
        revision = self.folder / 'SOURCE_REVISION'
        revision.write_bytes(b'a' * 40 + b'\n')
        index = self.folder / 'SHA256SUMS'
        line = hashlib.sha256(revision.read_bytes()).hexdigest() + '  SOURCE_REVISION\n'
        index.write_text(line + line)
        self.assertIn('single checksum', self.invoke('start', 2).stderr)
        index.write_text(line)
        revision.write_bytes(b'b' * 40 + b'\n')
        self.assertIn('Checksum mismatch', self.invoke('test', 2).stderr)
        for raw in (b'a' * 40, b'a' * 40 + b'\n\n'):
            revision.write_bytes(raw)
            index.write_text(hashlib.sha256(raw).hexdigest() + '  SOURCE_REVISION\n')
            self.assertIn('final newline', self.invoke('start', 2).stderr)
        self.assertEqual(list(self.home.iterdir()), [])

    @unittest.skipUnless(os.environ.get('BLUE_SOC_TRIAL'), 'Set BLUE_SOC_TRIAL to a reviewed local folder')
    def test_unpacked_delivery(self):
        self.folder = Path(os.environ['BLUE_SOC_TRIAL']).resolve()
        self.assertEqual((self.folder / 'try.sh').read_bytes(), SCRIPT.read_bytes())
        revision = (self.folder / 'SOURCE_REVISION').read_text().strip()
        self.assertRegex(revision, r'^[0-9a-f]{40}$')
        existing = self.home / '.blue-soc'
        existing.mkdir(mode=0o700)
        (existing / 'keep').write_text('unchanged')
        profile = self.home / ('.blue-soc-trial-' + revision)
        self.assertIn('No private trial', self.invoke('stop', 2).stderr)
        good = self.invoke('test', 0)
        self.assertIn('third-export  pass', good.stdout)
        self.assertIn('checkout  pass', good.stdout)
        self.assertIn('Missed required event "e06": Failed predicate on ParentImage.',
                      self.invoke('broken', 1).stdout)
        self.assertFalse(profile.exists())
        profile.symlink_to(existing)
        self.assertIn('No private trial', self.invoke('start', 2).stderr)
        profile.unlink()
        db = profile / 'data' / 'evidence.db'
        for turn in range(2):
            server = subprocess.Popen(['sh', self.folder / 'try.sh', 'start'], cwd=self.work, env=self.env,
                                      stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                      start_new_session=True)
            try:
                output = b''
                with selectors.DefaultSelector() as selector:
                    selector.register(server.stdout, selectors.EVENT_READ)
                    for _ in range(4):
                        self.assertTrue(selector.select(timeout=12), 'Lite startup timed out')
                        part = os.read(server.stdout.fileno(), 2048)
                        self.assertTrue(part, 'Trial exited before announcing a loopback URL')
                        output += part
                        url = re.search(rb'http://127\.0\.0\.1:(\d+)/#start\n', output)
                        if url:
                            break
                    self.assertTrue(url, 'No guided start URL')
                conn = http.client.HTTPConnection('127.0.0.1', int(url[1]), timeout=5)
                try:
                    conn.request('GET', '/api/v1/state', headers={'X-Workspace': 'demo-third-export'})
                    reply = conn.getresponse()
                    self.assertEqual(reply.status, 200)
                    state = json.loads(reply.read())
                finally:
                    conn.close()
                self.assertEqual((state['count'], len(state['cases'][0]['alerts'])), (8, 3))
                if turn:
                    self.assertEqual(db.stat().st_ino, inode)
                else:
                    inode = db.stat().st_ino
                self.assertEqual(self.invoke('test', 0).stdout, good.stdout)
                self.assertIn('Trial data retained', self.invoke('stop', 0).stdout)
                self.assertEqual(server.wait(timeout=12), 0)
                self.assertFalse((profile / 'stop.sock').exists())
                self.assertFalse(list(self.home.glob('.blue-soc-run.*')))
            finally:
                if server.poll() is None:
                    os.killpg(server.pid, signal.SIGTERM)
                server.communicate(timeout=12)
        self.assertIn('not running', self.invoke('stop', 2).stderr)
        self.assertEqual({p.name for p in existing.iterdir()}, {'keep'})
        self.assertEqual((existing / 'keep').read_text(), 'unchanged')
        self.assertEqual({p.name for p in self.home.iterdir()}, {profile.name, existing.name})


if __name__ == '__main__':
    unittest.main()
