"""Synthetic USTAR members and inert executable headers. No product build."""

import os
import sys

# Keep the sibling CLI named inspect.py from shadowing Python's own inspect
# when this test is run directly without isolated mode.
if (__name__ == "__main__" and sys.path
        and os.path.realpath(sys.path[0]) == os.path.dirname(os.path.realpath(__file__))):
    sys.path.pop(0)

import gzip
from hashlib import sha256
import importlib.util
import io
import json
from pathlib import Path
import struct
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch


SCRIPT = Path(__file__).with_name("inspect.py")
SPEC = importlib.util.spec_from_file_location("portable_check", SCRIPT)
checker = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(checker)


def executable(target, label):
    if target == "linux":
        header = struct.pack("<16sHHIQQQIHHHHHH", b"\x7fELF\x02\x01\x01", 2, 183, 1,
                             0x400078, 64, 0, 0, 64, 56, 1, 0, 0, 0)
        size = 120 + len(label)
        section = struct.pack("<IIQQQQQQ", 1, 5, 0, 0x400000, 0, size, size, 4096)
        return header + section + label
    header = struct.pack("<8I", 0xFEEDFACF, 0x0100000C, 0, 2, 2, 96, 0, 0)
    segment = struct.pack("<II16sQQQQiiII", 0x19, 72, b"__TEXT", 0x100000000,
                          4096, 0, 128 + len(label), 7, 5, 0, 0)
    entry = struct.pack("<IIQQ", 0x80000028, 24, 128, 0)
    return header + segment + entry + label


def sample(target="linux", edit=None, alter=None, headers=None, duplicate=False):
    names = ["LICENSE", "NOTICE", "RUN.md", "RUN.ru.md", "third_party/yaml.NOTICE"]
    names += ["third_party/" + name + ".LICENSE" for name in
              "go go-sqlite3 lib-pq lucide-react react react-dom scheduler yaml".split()]
    files = {name: b"synthetic text\n" for name in names}
    files["SOURCE_REVISION"] = b"a" * 40 + b"\n"
    programs = ["bluesoc"]
    if target == "linux":
        programs.extend(["bluesoc-agent", "bluesoc-endpoint"])
    for name in programs:
        files["bin/" + name] = executable(target, name.encode())
    if edit:
        edit(files)
    files["SHA256SUMS"] = "".join(
        sha256(files[name]).hexdigest() + "  " + name + "\n" for name in sorted(files)
    ).encode()
    if alter:
        alter(files)
    data = io.BytesIO()
    with tarfile.open(fileobj=data, mode="w", format=tarfile.USTAR_FORMAT) as writer:
        for name in sorted(files) + (["LICENSE"] if duplicate else []):
            member = tarfile.TarInfo("blue-soc-lite-" + target + "-arm64/" + name)
            member.size = len(files[name])
            member.mode = 0o755 if name.startswith("bin/") else 0o644
            if name == "RUN.md" and headers:
                headers(member)
            writer.addfile(member, io.BytesIO(files[name]))
    return gzip.compress(data.getvalue(), mtime=0)


class SyntheticArchive(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.root = Path(work.name)

    def put(self, data, name="fixture.tar.gz"):
        path = self.root / name
        path.write_bytes(data)
        return path

    def cli(self, *paths):
        p = subprocess.run([sys.executable, "-I", "-B", str(SCRIPT), *map(str, paths)],
                           cwd=self.root, capture_output=True, text=True, check=False)
        self.assertFalse(p.stderr)
        self.assertNotIn(str(self.root), p.stdout)
        return p.returncode, json.loads(p.stdout)

    def test_multiple_inputs_and_exact_observations(self):
        linux, mac = sample(), sample("darwin")
        paths = [self.put(linux), self.put(mac, "second.tar.gz")]
        status, result = self.cli(*paths)
        self.assertEqual((status, result["result"]), (0, "PASS"))
        self.assertEqual(set(self.root.iterdir()), set(paths))
        for i, (target, data, count) in enumerate([("linux", linux, 18), ("darwin", mac, 16)]):
            report = result["archives"][i]
            self.assertEqual(report["target"], target + "-arm64")
            self.assertEqual(report["revision"], "a" * 40)
            self.assertEqual(report["members"], count)
            self.assertEqual(report["sha256"], sha256(data).hexdigest())
            self.assertEqual(report["binary_sha256"]["bluesoc"],
                             sha256(executable(target, b"bluesoc")).hexdigest())

    def test_missing_extra_duplicate_and_path_escape(self):
        for edit in [
            lambda f: f.pop("RUN.ru.md"),
            lambda f: f.pop("third_party/yaml.NOTICE"),
            lambda f: f.pop("bin/bluesoc-agent"),
            lambda f: f.update({"../hidden": b"unknown"}),
            lambda f: f.update({"bin/dashboard": b"helper"}),
            lambda f: f.update({"SOURCE_REVISION": b"wrong"}),
            lambda f: f.update({"SOURCE_REVISION": b"0" * 40 + b"\n"}),
        ]:
            with self.assertRaises(checker.Rejected):
                checker.inspect_archive(self.put(sample(edit=edit)))
        with self.assertRaises(checker.Rejected):
            checker.inspect_archive(self.put(sample(duplicate=True)))

    def test_member_type_permissions_and_ownership(self):
        for key, value in [("type", tarfile.SYMTYPE), ("type", tarfile.DIRTYPE),
                           ("type", tarfile.XHDTYPE), ("type", tarfile.LNKTYPE),
                           ("mode", 0o755), ("mode", 0o4644), ("uid", 501),
                           ("uname", "someone"), ("name", "unrelated/RUN.md")]:
            with self.subTest(key=key, value=value):
                with self.assertRaises(checker.Rejected):
                    checker.inspect_archive(self.put(sample(headers=lambda i: setattr(i, key, value))))

    def test_changed_file_and_bad_manifest(self):
        for alter in [
            lambda f: f.update({"NOTICE": b"changed after hashing"}),
            lambda f: f.pop("SHA256SUMS"),
            lambda f: f.update({"SHA256SUMS": 2 * f["SHA256SUMS"]}),
            lambda f: f.update({"SHA256SUMS": f["SHA256SUMS"].replace(b"  ", b" ")}),
            lambda f: f.update({"SHA256SUMS": f["SHA256SUMS"] + b"0" * 64 + b"  SHA256SUMS\n"}),
        ]:
            with self.assertRaises(checker.Rejected):
                checker.inspect_archive(self.put(sample(alter=alter)))

    def test_rehashed_wrong_cpu_and_private_bytes(self):
        for target in ("darwin", "linux"):
            cpu_offset = 4 if target == "darwin" else 18
            bad = bytearray(executable(target, b"test"))
            bad[cpu_offset] = 0
            for data in [bad, b"not an executable", executable(target, b"/" + b"Users/synthetic/file")]:
                with self.assertRaises(checker.Rejected):
                    checker.inspect_archive(self.put(sample(target, edit=lambda f: f.update({"bin/bluesoc": data}))))
        block = b"-----BEGIN " + b"PRIVATE KEY-----\nsynthetic text\n"
        invalid = self.put(sample(edit=lambda f: f.update({"RUN.md": block})))
        valid = self.put(sample(), "valid.tar.gz")
        status, result = self.cli(invalid, valid)
        self.assertEqual((status, result["result"]), (1, "FAIL"))
        self.assertEqual(result["archives"][0], {"result": "FAIL", "index": 1, "reason": "private_material"})
        self.assertEqual(result["archives"][1]["result"], "PASS")

    def test_gzip_and_tar_framing(self):
        blob = sample()
        raw = gzip.decompress(blob)
        for data in [blob[:-2], blob + blob, gzip.compress(raw + b"x" * 512, mtime=0),
                     gzip.compress(raw[:512], mtime=0)]:
            with self.assertRaises(checker.Rejected):
                checker.inspect_archive(self.put(data))
        with patch.object(checker, "MAX_EXPANDED", 512):
            with self.assertRaisesRegex(checker.Rejected, "expansion_limit"):
                checker.inspect_archive(self.put(blob))
        link = self.root / "symlink"
        link.symlink_to(self.put(blob))
        with self.assertRaisesRegex(checker.Rejected, "invalid_input"):
            checker.inspect_archive(link)


if __name__ == "__main__":
    unittest.main()
