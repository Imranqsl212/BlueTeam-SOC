"""Check offline Linux bundle reads with tiny, inert files only."""

import gzip
from hashlib import sha256
import io
import os
from pathlib import Path
import sys
import tarfile
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import archive
from test_archive import fixture
import verify_linux


class LinuxBundleTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.source = self.root / "source"
        self.files = fixture(self.source)
        self.dest = self.root / "bundles"
        self.dest.mkdir()
        self.path = self.build("amd64")
        self.raw = self.path.read_bytes()
        self.checksum = sha256(self.raw).hexdigest()

    def build(self, arch):
        result = archive.build("linux-" + arch, self.source, self.dest)
        return self.dest / result["archive"]

    def reject(self, data):
        # Pin the modified bytes so failures exercise the inner checks.
        self.path.write_bytes(data)
        with self.assertRaises(archive.Invalid):
            verify_linux.read_bundle(self.path, sha256(data).hexdigest())

    def test_both_targets_return_the_original_bytes_and_all_eight_files(self):
        for arch, path in (("amd64", self.path), ("arm64", self.build("arm64"))):
            with self.subTest(arch=arch):
                self.assertEqual(path.name, f"blue-soc-agent-linux-{arch}.tar.gz")
                raw = path.read_bytes()
                before = set(self.dest.iterdir())
                result = verify_linux.read_bundle(path, sha256(raw).hexdigest())
                self.assertEqual(result, (arch, raw, self.files))
                self.assertIsInstance(result[1], bytes)
                self.assertTrue(all(isinstance(b, bytes) for b in result[2].values()))
                self.assertEqual(set(self.dest.iterdir()), before)

    def test_only_a_matching_lowercase_digest_is_accepted(self):
        for bad in ("", "0" * 64, "g" * 64, self.checksum[:-1], self.checksum.upper(),
                    self.checksum + "\n", self.checksum + "  " + self.path.name):
            with self.subTest(value=bad), self.assertRaises(archive.Invalid):
                verify_linux.read_bundle(self.path, bad)

    def test_wrong_name_or_conflicting_archive_prefix(self):
        for suffix in ("linux-arm64.tar.gz", "linux-386.tar.gz", "darwin-amd64.tar.gz",
                       "linux-amd64.tar.gz.bak", "linux-amd64.zip"):
            path = self.dest / ("blue-soc-agent-" + suffix)
            path.write_bytes(self.raw)
            with self.subTest(name=path.name), self.assertRaises(archive.Invalid):
                verify_linux.read_bundle(path, self.checksum)

    def test_missing_archive_or_directory_is_invalid(self):
        path = self.root / self.path.name
        with self.assertRaises(archive.Invalid):
            verify_linux.read_bundle(path, self.checksum)
        path.mkdir()
        with self.assertRaises(archive.Invalid):
            verify_linux.read_bundle(path, self.checksum)

    def test_linked_input_and_parent_are_rejected(self):
        other = self.root / self.path.name
        os.link(self.path, other)
        with self.assertRaises(archive.Invalid):
            verify_linux.read_bundle(self.path, self.checksum)
        other.unlink()
        alias = self.root / "alias"
        try:
            other.symlink_to(self.path)
            alias.symlink_to(self.dest, target_is_directory=True)
        except OSError as error:
            self.skipTest(f"Symlinks unavailable ({error.errno})")
        for path in (other, alias / self.path.name):
            with self.subTest(name=path.parent.name), self.assertRaises(archive.Invalid):
                verify_linux.read_bundle(path, self.checksum)

    def test_empty_truncated_corrupt_or_extra_compressed_data(self):
        crc = bytearray(self.raw)
        crc[-8] ^= 1
        for index, data in enumerate((b"", b"bad", gzip.decompress(self.raw),
                                      self.raw[:-1], bytes(crc), self.raw + b"junk",
                                      self.raw + self.raw)):
            with self.subTest(case=index):
                self.reject(data)

    def test_member_set_and_inner_checksums(self):
        files = dict(sorted(self.files.items()))
        manifest = files.pop("SHA256SUMS")
        altered = b"!" + files["bluesoc-agent"][1:]
        for changed in (files, {**files, "SHA256SUMS": manifest + manifest},
                        {**files, "SHA256SUMS": manifest, "extra": b"unexpected"},
                        {**files, "SHA256SUMS": manifest, "bluesoc-agent": altered}):
            with self.subTest(members=list(changed)):
                output = io.BytesIO()
                archive.write_archive(output, "blue-soc-agent-linux-amd64", changed, False)
                self.reject(output.getvalue())

    def test_tar_padding_and_record_boundaries(self):
        tar = gzip.decompress(self.raw)
        for index, data in enumerate((tar[:1023] + b"!" + tar[1024:], tar[:-1] + b"!",
                                      tar[:-512], tar + bytes(tarfile.RECORDSIZE))):
            with self.subTest(case=index):
                self.reject(gzip.compress(data, compresslevel=6, mtime=0))

    def test_invalid_tar_headers_even_with_valid_gzip_and_archive_digest(self):
        tar = gzip.decompress(self.raw)
        # Replace only the first header. A large declared size costs one block.
        prefix = "blue-soc-agent-linux-amd64/"
        for attrs in (dict(name=prefix + "../outside"), dict(name=prefix + "NOTICE"),
                      dict(type=tarfile.SYMTYPE, linkname="NOTICE", size=0),
                      dict(type=tarfile.LNKTYPE, linkname=prefix + "NOTICE", size=0),
                      dict(type=tarfile.DIRTYPE, size=0), dict(mode=0o777),
                      dict(size=0), dict(size=512 << 20)):
            with self.subTest(header=attrs):
                first = tarfile.TarInfo.frombuf(tar[:512], "ascii", "strict")
                for key, value in attrs.items():
                    setattr(first, key, value)
                changed = first.tobuf(format=tarfile.USTAR_FORMAT) + tar[512:]
                self.reject(gzip.compress(changed, compresslevel=6, mtime=0))


if __name__ == "__main__":
    unittest.main()
