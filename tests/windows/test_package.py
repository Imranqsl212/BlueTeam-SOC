"""Offline contract tests for Windows Lite packaging. No executable runs."""
from hashlib import sha256
from io import BytesIO
import os
from pathlib import Path
import runpy
from types import SimpleNamespace
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch
from zipfile import ZipFile

ROOT = Path(__file__).resolve().parents[2]
PACKAGE = runpy.run_path(str(ROOT / "ops/windows/package.py"))
SOURCE = (ROOT / PACKAGE["TEMPLATE"]).read_bytes()
REVISION = "a" * 40
TAG = "v0.2.0-rc.2"


def fake_executable():
    data = bytearray(512)
    data[:2] = b"MZ"
    data[60] = 128
    data[128:134] = b"PE\x00\x00\x64\x86"
    data[152:154] = b"\x0b\x02"
    return bytes(data)


def metadata(**changes):
    settings = {"GOOS": "windows", "GOARCH": "amd64", "CGO_ENABLED": "1",
                "-trimpath": "true", "vcs": "git", "vcs.revision": REVISION,
                "vcs.modified": "false", **changes}
    return {"Path": "bluesoc", "Deps": [{"Path": "github.com/mattn/go-sqlite3"}],
            "Settings": [{"Key": key, "Value": value} for key, value in settings.items()]}


class WindowsPackageTest(unittest.TestCase):
    def test_executable_identity(self):
        check = PACKAGE["check_executable"]
        binary = fake_executable()
        check(binary, metadata(), REVISION)
        for change in [{"GOARCH": "arm64"}, {"GOOS": "linux"}, {"CGO_ENABLED": "0"},
                       {"-trimpath": "false"}, {"vcs.modified": "true"},
                       {"vcs.revision": "f" * 40}]:
            with self.subTest(change=change), self.assertRaises(ValueError):
                check(binary, metadata(**change), REVISION)
        for data in [b"bad", binary[:300], binary.replace(b"PE", b"XY"),
                     binary.replace(b"\x64\x86", b"\x64\xaa"), binary + b"/" + b"Users/" + b"example"]:
            with self.assertRaises(ValueError):
                check(data, metadata(), REVISION)
        for changes in [{"Deps": []}, {"Path": "bluesoc/cmd/bluesoc-agent"}]:
            with self.assertRaises(ValueError):
                check(binary, {**metadata(), **changes}, REVISION)

    def test_installer_is_pinned_and_self_contained(self):
        h = sha256(fake_executable()).hexdigest()
        files = PACKAGE["scripts"](SOURCE, TAG, h)
        self.assertEqual(set(files), {"install-windows.ps1", "one-command.txt"})
        for data in files.values():
            text = data.decode("ascii")
            self.assertIn(h, text)
            self.assertIn(f"/releases/download/{TAG}/blue-soc-lite-windows-amd64.zip", text)
            self.assertLess(text.index("Get-FileHash"), text.index("Expand-Archive"))
            self.assertLess(text.index("Expand-Archive"), text.index("::Move("))
            self.assertLess(text.index("::Move("), text.index("bluesoc.exe"))
            self.assertNotRegex(text.lower(), r"invoke-expression|\biex\b|executionpolicy|unblock-file|skipcertificatecheck|-force\b")
        self.assertEqual(len(files["one-command.txt"].splitlines()), 1)
        command = files["one-command.txt"]
        self.assertIn(b"start -home data -port 0", command)
        self.assertIn(b"Start-Process", command)
        self.assertNotIn(b"$Archive", command)
        self.assertNotIn(b"$Start", command)
        for guard in (b"Is64BitProcess", b"ReparsePoint", b"Test-Path -LiteralPath", b"-ne $Expected"):
            self.assertIn(guard, command)
        self.assertLess(command.index(b"Test-Path -LiteralPath"), command.index(b"Invoke-WebRequest"))
        self.assertEqual(PACKAGE["scripts"](SOURCE.replace(b"\r\n", b"\n").replace(b"\n", b"\r\n"), TAG, h), files)
        with self.assertRaises(ValueError):
            PACKAGE["scripts"](SOURCE.replace(b"Get-FileHash", b"omitted"), TAG, h)
        for tag, value in [("latest", h), (TAG + "/extra", h), (TAG + "'", h), (TAG, "bad")]:
            with self.assertRaises(ValueError):
                PACKAGE["scripts"](SOURCE, tag, value)

    def test_private_kit_only_uses_the_local_zip(self):
        checksum = sha256(fake_executable()).hexdigest()
        files = PACKAGE["scripts"](SOURCE, None, checksum)
        self.assertEqual(set(files), {"install-windows.ps1", "one-command.txt"})
        for raw in files.values():
            text = raw.decode("ascii")
            self.assertIn(checksum, text)
            self.assertNotRegex(text.lower(), r"https?:|\$url|webrequest|@release_tag@|@zip_sha256@")
            self.assertNotRegex(text.lower(), r"invoke-expression|\biex\b|executionpolicy|unblock-file|-force\b")
            self.assertLess(text.index("Test-Path -LiteralPath"), text.index("[IO.File]::Copy"))
            self.assertLess(text.index("$File.Attributes"), text.index("[IO.File]::Copy"))
            self.assertLess(text.index("Get-FileHash"), text.index("Expand-Archive"))
            self.assertLess(text.index("Expand-Archive"), text.index("::Move("))
            self.assertLess(text.index("::Move("), text.index("bluesoc.exe"))
            for expected in ("local fixed drive", "ReparsePoint", "Is64BitProcess",
                             "Archive SHA-256 mismatch", "start -home data -port 0"):
                self.assertIn(expected, text)
        command = files["one-command.txt"]
        self.assertEqual(len(command.splitlines()), 1)
        self.assertTrue(command.startswith(b"& { $Archive = '.\\blue-soc-lite-windows-amd64.zip'; "))
        self.assertNotIn(b"$Start", command)
        self.assertIn(b"if (!$Archive) { throw", files["install-windows.ps1"])
        self.assertEqual(files, PACKAGE["scripts"](SOURCE.replace(b"\r\n", b"\n").replace(b"\n", b"\r\n"), None, checksum))
        with self.assertRaises(ValueError):
            PACKAGE["scripts"](SOURCE, None, "bad")
        for field in (b"Get-FileHash", b"$Url =", b"Expand-Archive", b"Start-Process"):
            with self.assertRaises(ValueError):
                PACKAGE["scripts"](SOURCE.replace(field, b"omitted"), None, checksum)
        with self.assertRaises(ValueError):
            PACKAGE["scripts"](SOURCE + b"\nInvoke-WebRequest http://example.invalid", None, checksum)

    def test_reproducible_archive_and_independent_digests(self):
        payload = {"bluesoc.exe": fake_executable(), "RUN.md": b"help",
                   "SOURCE_REVISION": (REVISION + "\n").encode()}
        zipped = PACKAGE["archive"](payload)
        self.assertEqual(zipped, PACKAGE["archive"](dict(reversed(list(payload.items())))))
        with ZipFile(BytesIO(zipped)) as package:
            self.assertEqual(set(package.namelist()), {"app/" + key for key in payload} | {"app/SHA256SUMS"})
            for name, data in payload.items():
                self.assertEqual(package.read("app/" + name), data)
            expected = "".join(f"{sha256(payload[k]).hexdigest()}  {k}\n" for k in sorted(payload))
            self.assertEqual(package.read("app/SHA256SUMS").decode("ascii"), expected)
            self.assertTrue(all(item.date_time == (1980, 1, 1, 0, 0, 0) for item in package.infolist()))

    def test_complete_notices_and_regular_sources(self):
        expected = {"LICENSE", "NOTICE", "third_party/yaml.NOTICE"}
        expected.update(f"third_party/{name}.LICENSE" for name in [
            "go", "go-sqlite3", "lib-pq", "lucide-react", "react", "react-dom", "scheduler", "yaml"
        ])
        self.assertEqual(set(PACKAGE["ATTRIBUTION"]), expected)
        read = PACKAGE["source_files"]
        for entry in [b"", b"120000 blob abc 4\tLICENSE\0", b"100644 blob abc 0\tLICENSE\0",
                      b"100644 blob abc 4\tunrelated\0", b"100644 blob abc 9999999\tNOTICE\0"]:
            with self.subTest(entry=entry), patch.dict(read.__globals__, run=lambda *args: entry):
                with self.assertRaises(ValueError):
                    read(REVISION)

    def test_fixed_files_and_fresh_destination(self):
        import json

        def output(*args):
            if args[0] == "go":
                return json.dumps(metadata()).encode()
            def material(name):
                return SOURCE if name == PACKAGE["TEMPLATE"] else name.encode()
            if args[1] == "ls-tree":
                return b"".join(f"100644 blob abc {len(material(name))}\t{name}\0".encode() for name in args[5:])
            if args[1] == "cat-file":
                return material(args[3].split(":", 1)[1])
            return REVISION.encode() if args[-1] == "HEAD" else b""

        with TemporaryDirectory(prefix="Blue SOC # ") as tmp:
            root = Path(tmp)
            binary = root / "bluesoc.exe"
            binary.write_bytes(fake_executable())
            (root / "extra.txt").write_bytes(b"unrelated")
            args = SimpleNamespace(binary=binary, out=root / "bundle", tag=TAG)
            build = PACKAGE["package"]
            with patch.dict(build.__globals__, run=output), patch("builtins.print"):
                build(args)
                with self.assertRaises(ValueError):
                    build(args)
                offline = SimpleNamespace(binary=binary, out=root / "offline", tag=None)
                build(offline)
                self.assertEqual((args.out / PACKAGE["ZIP"]).read_bytes(),
                                 (offline.out / PACKAGE["ZIP"]).read_bytes())
                pinned = (offline.out / PACKAGE["INSTALLER"]).read_bytes()
                self.assertIn(sha256((offline.out / PACKAGE["ZIP"]).read_bytes()).hexdigest().encode(), pinned)
                self.assertNotIn(b"https:", pinned)
            self.assertEqual({x.name for x in args.out.iterdir()},
                             {"blue-soc-lite-windows-amd64.zip", "one-command.txt",
                              "install-windows.ps1", "SHA256SUMS"})
            with ZipFile(args.out / PACKAGE["ZIP"]) as package:
                expected = {*PACKAGE["ATTRIBUTION"], "bluesoc.exe", "SOURCE_REVISION", "RUN.md", "SHA256SUMS"}
                self.assertEqual(set(package.namelist()), {"app/" + name for name in expected})
            with self.assertRaises(ValueError):
                PACKAGE["regular"](binary, 42)
            os.link(binary, root / "other.exe")
            with self.assertRaises(ValueError):
                PACKAGE["regular"](binary, 1024)


if __name__ == "__main__":
    unittest.main()
