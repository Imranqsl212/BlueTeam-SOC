import hashlib
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

from convert import MAX_INPUT, convert, project
from fixture import sample

ROOT = Path(__file__).resolve().parent
EXPECTED = (ROOT / "testdata" / "projected.jsonl").read_bytes()


class ConverterTest(unittest.TestCase):
    def test_native_record(self):
        raw = sample()
        converted, skipped = convert(raw)
        self.assertEqual(skipped, 0)
        self.assertEqual(converted, EXPECTED)
        event = json.loads(converted)
        self.assertEqual(event["EVTX"]["sha256"], hashlib.sha256(raw).hexdigest())
        self.assertEqual(event["System"]["EventRecordID"], 1)
        self.assertEqual(event["EventData"]["Image"], r"C:\Lab\LedgerExport.exe")
        self.assertEqual(event["System"]["TimeCreated"]["SystemTime"], "2026-03-10T09:00:40.0000000Z")

    def test_malformed_native(self):
        raw = sample()
        for value in [b"", b"not an EVTX", raw[:-1], bytes(len(raw)), bytes(MAX_INPUT + 1)]:
            with self.assertRaises((ValueError, RuntimeError)):
                convert(value)
        for offset in (124, 4096 + 124, 4096 + 600):
            changed = bytearray(raw)
            changed[offset] ^= 1
            with self.assertRaises((ValueError, RuntimeError)):
                convert(changed)

    def test_mapping(self):
        event = json.loads(EXPECTED)
        system = event["System"]
        for key in ["TimeCreated", "Provider"]:
            system[key] = {"#attributes": system[key]}
        system["EventID"] = {"#text": 1}

        def transform():
            return project({"event_record_id": 1, "data": json.dumps({"Event": event})}, "test")

        self.assertEqual(transform()["EventData"]["User"], "demo-analyst")
        system["EventID"] = 3
        self.assertIsNone(transform())
        system["EventID"] = 1
        for fields, key, value in [
            (system, "TimeCreated", {"#attributes": {"SystemTime": "2026-04-04"}}),
            (system, "EventRecordID", 9),
            (system, "Computer", "bad\nhost"),
            (event["EventData"], "ProcessGuid", "42"),
            (event["EventData"], "ParentProcessGuid", "00000000-0000-0000-0000-000000000000"),
            (event["EventData"], "Image", "x" * 513),
        ]:
            previous = fields[key]
            fields[key] = value
            with self.assertRaises(ValueError):
                transform()
            fields[key] = previous
        with self.assertRaises(ValueError):
            project({"data": '{"Event":{},"event":{}}'}, "test")

    def test_cli_writes_new_private_file_only(self):
        with tempfile.TemporaryDirectory(dir=ROOT) as temp:
            path = Path(temp)
            source, out = path / "sample.evtx", path / "output.jsonl"

            def run():
                return subprocess.run(
                    [sys.executable, "-I", str(ROOT / "convert.py"), str(source), str(out)],
                    capture_output=True, timeout=20,
                )

            source.write_bytes(b"malformed-sensitive")
            res = run()
            self.assertNotEqual(res.returncode, 0)
            self.assertNotIn(b"malformed-sensitive", res.stderr + res.stdout)
            self.assertFalse(out.exists())
            source.write_bytes(sample())
            good = run()
            self.assertEqual(good.returncode, 0, good.stderr)
            self.assertEqual(out.read_bytes(), EXPECTED)
            self.assertEqual(source.read_bytes(), sample())
            self.assertEqual(out.stat().st_mode & 0o077, 0)
            out.write_bytes(b"do not replace")
            self.assertNotEqual(run().returncode, 0)
            self.assertEqual(out.read_bytes(), b"do not replace")
            other = path / "input-link"
            other.symlink_to(source)
            source, out = other, path / "new.jsonl"
            self.assertNotEqual(run().returncode, 0)
            self.assertFalse(out.exists())


if __name__ == "__main__":
    unittest.main()
