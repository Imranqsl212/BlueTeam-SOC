"""Exercise a trusted POSIX Lite executable on this checkout's synthetic inputs.

A portable kit needs neither a host agent nor an installed compiler. Supply the
digest of the executable, not its archive. Only loopback and temporary stores
are used. No vendor, model, daemon or production credentials are needed.
"""

import argparse
from collections import Counter
from contextlib import contextmanager, closing
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import select
import signal
import sqlite3
import stat
import subprocess
import sys
import tempfile
import time

ROOT = Path(__file__).resolve().parents[2]
READERS = dict(sysmon=2, wazuh=1, auth=2, zeek=2, suricata=2, cloudtrail=2, endpoint=1)
SOURCES = dict(nginx=2, app=3, linux=8, docker=5, cloudtrail=3, cloudflare=3)
PREPARE = ('docker', 'cloudtrail', 'cloudflare')
MARKERS = (
    b'192.0.2.17', b'omit.invalid', b'0123456789abcdef', b'RayID', b'ClientIP',
    b'arn:aws', b'AROATEST', b'principalId', b'07f46df8', b'001122334455', b'OMIT',
)


def require(condition, reason):
    if not condition:
        raise ValueError(reason)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def regular(path, limit):
    info = path.lstat()
    require(stat.S_ISREG(info.st_mode) and 0 < info.st_size <= limit, 'Expected a bounded regular file')
    data = path.read_bytes()
    require(len(data) == info.st_size, 'Input changed during the read')
    return data


def fixtures(base, group, expected):
    folder = ROOT / 'internal' / group / 'testdata'
    result = {}
    for name, count in expected.items():
        file = name + ('.log' if name == 'auth' else '.jsonl')
        src = folder / file
        require(src.resolve() == src, 'Use the unmodified checkout fixtures')
        raw = regular(src, 1 << 20)
        require(raw.endswith(b'\n') and raw.count(b'\n') == count, 'Unexpected sample size for ' + name)
        result[name] = base / (group + '-' + file)
        with result[name].open('xb') as stream:
            stream.write(raw)
    return result


def run(program, base, args, expected=0):
    job = subprocess.run(
        [program, *args], cwd=base, env=environment(base), timeout=30,
        stdin=subprocess.DEVNULL, capture_output=True,
    )
    require(job.returncode == expected, args[0] + ' returned ' + str(job.returncode))
    if expected:
        require(not job.stdout, 'Unexpected output on refusal')
        return
    require(not job.stderr and len(job.stdout) < 65536, 'Unexpected command output')
    return json.loads(job.stdout)


def environment(base):
    return dict(HOME=str(base), TMPDIR=str(base), LANG='C', LC_ALL='C', GOMAXPROCS='2')


def sync(program, base):
    db = base / 'stream.db'
    inputs = fixtures(base, 'readers', READERS)
    results = {}
    for name, count in READERS.items():
        # Use one alias across formats. Each profile must have its own cursor.
        args = ['sync', '-db', db, '-file', inputs[name], '-source', 'review', '-format', name, '-batch', '500']
        first = run(program, base, [*args, '-apply'])
        require(first['committed'] and first['before'] == 0 and first['through'] == count, name + ' cursor')
        require(first['summary']['accepted'] == count and not first['pending'], name + ' intake')
        results[name] = (args, first['workspace'])
    require(len({w for _, w in results.values()}) == len(inputs), 'Cursors overlapped')
    for name, (args, workspace) in reversed(list(results.items())):
        again = run(program, base, [*args, '-apply'])
        require(again['workspace'] == workspace and not again['committed'], name + ' repeat')
        require(again['before'] == again['through'] == READERS[name] and not again['pending'], name + ' resume')
    with closing(sqlite3.connect(db.as_uri() + '?mode=ro', uri=True)) as conn:
        for name, (_, w) in results.items():
            count, = conn.execute('SELECT count(*) FROM events WHERE w=?', (w,)).fetchone()
            require(count == READERS[name], name + ' persisted rows')


def prepare(program, base):
    inputs = fixtures(base, 'serviceinput', SOURCES)
    for trusted in (False, True):
        args = ['check-pair', '-nginx', inputs['nginx'], '-app', inputs['app'],
                '-route', '/api/login', '-route', '/api/orders']
        if trusted:
            args.append('-trust-gateway')
        report = run(program, base, args)
        require(report['trust_gateway'] == trusted, 'Pairing policy')
        require(report['paired_requests'] == (2 if trusted else 0), 'Trust and pairing')
        require(report['counted_requests'] == 2 and report['app']['deployments'] == 1, 'Request count')
    for name in PREPARE:
        flags = ['prepare-export', '-format', name, '-file', inputs[name]]
        reply = run(program, base, flags)
        require(reply['mode'] == 'review' and reply['rows'] == SOURCES[name], name + ' preview')
        out = base / (name + '-approved.jsonl')
        flags.extend(['-out', out, '-confirm'])
        run(program, base, [*flags, '0' * 64], 2)
        require(not out.exists(), 'Changed approval wrote a file')
        written = run(program, base, [*flags, reply['review_sha256']])
        require(written['mode'] == 'written' and written['rows'] == SOURCES[name], name + ' confirmation')
        require(stat.S_IMODE(out.stat().st_mode) == 0o600, 'Output file permission')
        inputs[name] = out
    return {name: regular(path, 1 << 20).decode() for name, path in inputs.items()}


@contextmanager
def serve(program, base):
    proc = subprocess.Popen(
        [program, 'serve', '-port', '0', '-db', base / 'site.db'], cwd=base, env=environment(base),
        stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, bufsize=0,
    )
    try:
        until = time.monotonic() + 15
        startup = bytearray()
        while time.monotonic() < until:
            if not select.select([proc.stdout], [], [], 0.5)[0]:
                continue
            chunk = os.read(proc.stdout.fileno(), 2048)
            require(chunk, 'Server exited before startup')
            startup.extend(chunk)
            require(len(startup) <= 65536, 'Unexpected startup output')
            port = re.search(rb'http://127\.0\.0\.1:(\d{1,5})(?=[/\s])', startup)
            if port:
                yield int(port[1])
                break
        else:
            raise TimeoutError('Startup took too long')
    finally:
        if proc.poll() is None:
            proc.send_signal(signal.SIGINT)
        try:
            status = proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=5)
            raise
        finally:
            proc.stdout.close()
        if sys.exc_info()[0] is None:
            require(status == 0, 'Unexpected stop')


def request(port, path, payload=None, space='svc-kit'):
    with closing(http.client.HTTPConnection('127.0.0.1', port, timeout=8)) as conn:
        headers = {'Origin': 'http://127.0.0.1:' + str(port), 'X-Workspace': space,
                   'Content-Type': 'application/json'}
        body = None if payload is None else json.dumps(payload).encode()
        conn.request('GET' if body is None else 'POST', '/api/v1/services/' + path, body, headers)
        response = conn.getresponse()
        require(response.status == 200, 'Service returned HTTP ' + str(response.status))
        data = response.read(2_000_001)
        require(len(data) <= 2_000_000, 'Oversized response')
        return json.loads(data)


def probe(port, query, size):
    page = request(port, 'shop/events?' + query)
    events = page['events']
    require(len(events) == size and not page['truncated'] and not page.get('next'), 'Unexpected query result')
    return events


def live_evidence(port):
    records = {}
    for name, size in SOURCES.items():
        for event in probe(port, 'source_id=' + name, size):
            require(event['host'] == 'shop' and event['attrs']['source_id'] == name, 'Input scoping')
            require(event['id'] not in records, 'Repeated event ID')
            records[event['id']] = event
    probe(port, 'kind=edge_decision&action=block', 2)
    probe(port, 'edge_source=ratelimit&action=log', 1)
    updates = probe(port, 'kind=cloud_management&action=UpdateRole', 2)
    require(sorted(x['attrs']['outcome'] for x in updates) == ['error_reported', 'unconfirmed'],
            'Unexpected management result')
    probe(port, 'source_id=cloudtrail&region=us-east-1&action=GetRole', 1)
    stopped, = probe(port, 'source_id=docker&action=die', 1)
    alias = stopped['attrs']['container_ref']
    require(re.fullmatch('[0-9a-f]{32}', alias), 'Unexpected container reference')
    probe(port, 'container_ref=' + alias, 5)
    return records


def evidence(base, records):
    db = base / 'site.db'
    with closing(sqlite3.connect(db.as_uri() + '?mode=ro', uri=True)) as conn:
        require(conn.execute('PRAGMA integrity_check').fetchall() == [('ok',)], 'SQLite integrity')
        require(not conn.execute('PRAGMA foreign_key_check').fetchall(), 'SQLite references')
        items = conn.execute("""
            SELECT s.iid, s.id, s.ts, s.received, e.data, o.raw
            FROM service_events s JOIN events e ON e.w=s.w AND e.id=s.id
            JOIN originals o ON o.w=s.w AND o.id=s.id
            WHERE s.w='svc-kit' AND s.sid='shop' ORDER BY s.ts DESC, s.id DESC
        """).fetchall()
    require(Counter(row[0] for row in items) == SOURCES, 'Stored rows by input')
    require(set(row[1] for row in items) == records.keys(), 'Event IDs differ between HTTP and SQLite')
    for _, identity, _, _, record, original in items:
        require(json.loads(record) == records[identity], 'HTTP and SQLite event content differ')
        require(all(m not in record.encode() and m not in original for m in MARKERS),
                'A synthetic source marker reached persistent evidence')
    return items


def exercise(program, base):
    sync(program, base)
    inputs = prepare(program, base)
    definition = dict(id='shop', name='River shop', owner='retail', domain='shop.test',
                      environment='production', routes=['/', '/api/login', '/api/orders'])
    sources = [dict(id=k, format=k, mode='import', resource='node-one', trusted_request_id=k in ('nginx', 'app'))
               for k in SOURCES]
    original = None
    for first in (True, False):
        with serve(program, base) as port:
            if first:
                w = request(port, 'workspaces', {'id': 'kit'}, space='demo-third-export')
                require(w['workspace'] == 'svc-kit', 'New practice workspace')
                request(port, 'shop/connect', dict(create=True, service=definition, sources=sources))
            for name, n in SOURCES.items():
                stats = request(port, 'shop/sources/' + name + '/import', {'data': inputs[name]})
                require(stats['accepted'] == (n if first else 0) and stats['duplicates'] == (0 if first else n),
                        name + ' repeated import')
                require(stats['invalid'] == stats['conflicts'] == 0, name + ' skipped input')
            records = live_evidence(port)
        current = evidence(base, records)
        if first:
            original = current
        else:
            require(current == original, 'Evidence changed on restart or duplicate import')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('program', type=Path)
    parser.add_argument('--sha256', required=True, help='Trusted digest of the unpacked Lite executable')
    args = parser.parse_args()
    require(sys.platform in ('darwin', 'linux'), 'Use a POSIX Lite test system')
    if not re.fullmatch('[0-9a-f]{64}', args.sha256):
        parser.error('Expected a lowercase SHA-256 string')
    payload = regular(args.program, 64 << 20)
    if digest(payload) != args.sha256:
        parser.error('Unexpected Lite executable')
    with tempfile.TemporaryDirectory(prefix='blue-inputs-') as name:
        base = Path(name).resolve()
        program = base / 'bluesoc'
        with program.open('xb') as out:
            out.write(payload)
        program.chmod(0o500)
        del payload
        exercise(program, base)
    require(not base.exists(), 'Temporary directory still present')
    print(json.dumps(dict(status='PASS', executable_sha256=args.sha256, profiles=READERS,
                          stored_per_source=SOURCES, duplicate_imports=sum(SOURCES.values()),
                          restart=True, api_matches_sqlite=True, temporary_data_removed=True), sort_keys=True))


if __name__ == '__main__':
    os.umask(0o077)
    main()
