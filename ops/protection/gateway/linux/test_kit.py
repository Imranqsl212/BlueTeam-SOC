"""No executable is run and no system setting is changed by these tests."""

import json
from pathlib import Path
import struct
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import kit


def elf_table(machine, kind):
    # A synthetic header table with no executable contents.
    data = bytearray(64 + 2 * 56)
    data[:7] = b"\x7fELF\x02\x01\x01"
    struct.pack_into("<HH", data, 16, 2, machine)
    struct.pack_into("<Q", data, 32, 64)
    struct.pack_into("<HH", data, 54, 56, 2)
    struct.pack_into("<I", data, 64, 1)
    struct.pack_into("<I", data, 120, kind)
    return bytes(data)


class LinuxGatewayKit(unittest.TestCase):
    def test_static_target(self):
        for arch, (machine, _) in kit.ARCH.items():
            kit.static_elf(elf_table(machine, 6), arch)
            other = "amd64" if arch == "arm64" else "arm64"
            for bad in (elf_table(machine, 2), elf_table(machine, 3), elf_table(machine, 6)[:-1],
                        elf_table(kit.ARCH[other][0], 6), elf_table(machine, 6) + b"/.work/cache"):
                with self.assertRaises(kit.pkg.Invalid):
                    kit.static_elf(bad, arch)

    def test_proof_requires_complete_matching_run(self):
        digest = kit.pkg.sha(kit.checksums({"bin/nginx": b"example"}))
        expected = {"profile": "gateway-linux-v1", "status": "PASS", "checks": 8,
                    "machine": "aarch64", "sha256sums": digest}
        raw = json.dumps(expected).encode()
        self.assertEqual(kit.proof(raw, digest, "arm64"), "aarch64")
        self.assertEqual(kit.proof(raw, digest, "amd64"), "aarch64")
        for update in ({"status": "FAIL"}, {"checks": 7}, {"checks": 8.0}, {"extra": 1},
                       {"sha256sums": "0" * 64}, {"machine": "x86_64"}):
            with self.assertRaises(kit.pkg.Invalid):
                kit.proof(json.dumps({**expected, **update}).encode(), digest, "arm64")
        with self.assertRaises(kit.pkg.Invalid):
            kit.proof(raw[:-1] + b', "checks":8}', digest, "arm64")

    def test_canonical_checksum_order(self):
        a = {"bin/blue-gateway-check": b"test", "LICENSE": b"example"}
        self.assertEqual(kit.checksums(a), kit.checksums(dict(reversed(list(a.items())))))
        self.assertEqual(kit.checksums(a).splitlines()[0], (kit.pkg.sha(b"example") + "  LICENSE").encode())
        self.assertNotEqual(kit.checksums(a), kit.checksums({**a, "LICENSE": b"changed"}))


if __name__ == "__main__":
    unittest.main()
