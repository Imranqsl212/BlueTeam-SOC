"""Exercise unsigned agent archives using inert files and temporary directories."""

from hashlib import sha256
import importlib.util
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch
import zipfile


SCRIPT = Path(__file__).with_name("archive.py").resolve()
SPEC = importlib.util.spec_from_file_location("agent_archive", SCRIPT)
archive = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(archive)


def fixture(path, windows=False):
    path.mkdir()
    names = ["LICENSE", "NOTICE", "agents.md", "go.LICENSE"]
    names.extend("bluesoc-" + role + (".exe" if windows else "")
                 for role in ("endpoint", "agent", "setup"))
    files = {name: b"synthetic\x00" + name.encode() + b"\n" for name in names}
    files["SHA256SUMS"] = "".join(
        f"{sha256(files[name]).hexdigest()}  {name}\n" for name in sorted(files)
    ).encode()
    for name, data in files.items():
        (path / name).write_bytes(data)
    return files


class ArchiveTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.source = self.root / "build"
        self.files = fixture(self.source)
        self.dest = self.root / "output"
        self.dest.mkdir()

    def test_cli_and_reproducible_round_trip_all_six_targets(self):
        windows = self.root / "windows"
        windows_files = fixture(windows, True)
        for system in ("linux", "darwin", "windows"):
            for cpu in ("amd64", "arm64"):
                target = system + "-" + cpu
                prefix = "blue-soc-agent-" + target
                is_zip = system == "windows"
                name = prefix + (".zip" if is_zip else ".tar.gz")
                source, files = (windows, windows_files) if is_zip else (self.source, self.files)
                expected = {prefix + "/" + k: v for k, v in files.items()}
                with self.subTest(target=target):
                    result = subprocess.run(
                        [sys.executable, "-I", "-B", str(SCRIPT), target, source, self.dest],
                        capture_output=True, text=True, check=False,
                    )
                    self.assertEqual(result.returncode, 0, result.stderr)
                    saved = self.dest / name
                    digest = sha256(saved.read_bytes()).hexdigest()
                    self.assertEqual(json.loads(result.stdout), {
                        "archive": name, "sha256": digest, "unsigned": True, "members": 8,
                    })
                    self.assertEqual((self.dest / (name + ".sha256")).read_bytes(),
                                     f"{digest}  {name}\n".encode())
                    for path in source.iterdir():
                        os.utime(path, (123456789, 123456789))
                    archive.build(target, source, self.root)
                    self.assertEqual(saved.read_bytes(), (self.root / name).read_bytes())
                    if is_zip:
                        with zipfile.ZipFile(saved) as reader:
                            self.assertEqual(len(reader.namelist()), len(expected))
                            self.assertEqual({k: reader.read(k) for k in reader.namelist()}, expected)
                            for entry in reader.infolist():
                                self.assertEqual(entry.date_time, (1980, 1, 1, 0, 0, 0))
                                self.assertTrue(stat.S_ISREG(entry.external_attr >> 16))
                    else:
                        with tarfile.open(saved, mode="r:gz") as reader:
                            self.assertEqual(len(reader.getnames()), len(expected))
                            for item in reader:
                                self.assertTrue(item.isfile())
                                self.assertEqual((item.uid, item.gid, item.mtime), (0, 0, 0))
                                binary = Path(item.name).name.startswith("bluesoc-")
                                self.assertEqual(item.mode, 0o700 if binary else 0o600)
                                self.assertEqual(reader.extractfile(item).read(), expected[item.name])

    def rejected(self, source=None, dest=None, target="linux-amd64"):
        with self.assertRaises((archive.Invalid, OSError)):
            archive.build(target, source or self.source, dest or self.dest)
        self.assertEqual(list(self.dest.iterdir()), [])

    def test_exact_inputs_required(self):
        self.rejected(target="windows-amd64")
        self.rejected(target="linux-386")
        self.rejected(dest=self.root / "missing")
        self.rejected(dest=self.source)
        self.assertEqual(set(os.listdir(self.source)), set(self.files))
        extra = self.source / ".unlisted"
        extra.write_bytes(b"unexpected")
        self.rejected()
        extra.unlink()
        extra.mkdir()
        self.rejected()
        extra.rmdir()
        (self.source / "LICENSE").unlink()
        self.rejected()
        (self.source / "LICENSE").mkdir()
        self.rejected()

    def test_manifest_format_and_digests_are_mandatory(self):
        manifest = self.source / "SHA256SUMS"
        data = self.files[manifest.name]
        manifest.unlink()
        self.rejected()
        for bad in (b"", data + data, data.rstrip(), data.replace(b"  ", b" "),
                    data + b"0" * 64 + b"  SHA256SUMS\n", data.replace(b"LICENSE", b"../FILE")):
            manifest.write_bytes(bad)
            self.rejected()
        manifest.write_bytes(data)
        (self.source / "bluesoc-agent").write_bytes(b"wrong data")
        self.rejected()

    def test_hard_link_to_a_listed_file_is_rejected(self):
        os.link(self.source / "NOTICE", self.root / "other")
        self.rejected()

    def test_links_are_rejected_even_with_matching_content(self):
        source_alias = self.root / "source-alias"
        output_alias = self.root / "output-alias"
        try:
            source_alias.symlink_to(self.source, target_is_directory=True)
            output_alias.symlink_to(self.dest, target_is_directory=True)
        except OSError as error:
            self.skipTest(f"Symlinks unavailable ({error.errno})")
        self.rejected(source=source_alias)
        self.rejected(dest=output_alias)
        nested = self.root / "nested"
        nested.mkdir()
        fixture(nested / "inner")
        alias = self.root / "nested-alias"
        alias.symlink_to(nested, target_is_directory=True)
        self.rejected(source=alias / "inner")
        notice = self.source / "NOTICE"
        notice.rename(self.root / "original")
        notice.symlink_to(self.root / "original")
        self.rejected()

    def test_outputs_are_exclusive_and_never_replace_existing_files(self):
        filename = "blue-soc-agent-linux-amd64.tar.gz"
        for suffix in ("", ".sha256"):
            existing = self.dest / (filename + suffix)
            existing.write_bytes(b"keep me")
            with self.assertRaises(FileExistsError):
                archive.build("linux-amd64", self.source, self.dest)
            self.assertEqual(list(self.dest.iterdir()), [existing])
            self.assertEqual(existing.read_bytes(), b"keep me")
            existing.unlink()

    def test_read_back_detects_same_size_byte_changes_and_removes_failed_outputs(self):
        write_archive = archive.write_archive

        def altered(output, prefix, files, windows):
            data = files["NOTICE"]
            write_archive(output, prefix, {**files, "NOTICE": b"!" + data[1:]}, windows)

        windows = self.root / "windows"
        fixture(windows, True)
        with patch.object(archive, "write_archive", altered):
            self.rejected()
            self.rejected(source=windows, target="windows-arm64")


if __name__ == "__main__":
    unittest.main()
