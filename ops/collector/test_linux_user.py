"""Offline filesystem fixtures only. No real home, collector, systemd or network."""

import contextlib
import errno
from hashlib import sha256
import io
import os
from pathlib import Path
import struct
import tempfile
import unittest
from unittest import mock

import linux_user as installer


class Interrupted(Exception):
    """Simulate a stop at a specific atomic publication boundary."""


class LinuxUserFiles(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.home = Path(work.name) / "synthetic user"
        self.home.mkdir(mode=0o700)
        self.source = self.home / "prepared"
        self.source.mkdir()
        self.app = installer.Installation(self.home, "aarch64")

    def prepared(self, version, machine="aarch64"):
        # Only ELF identification fields and inert labels. Nothing is executed.
        request = ["install", "--source", str(self.source), "--confirm"]
        checks = []
        for name in installer.PROGRAMS:
            data = bytearray(64)
            data[:7] = b"\x7fELF\x02\x01\x01"
            struct.pack_into("<HH", data, 16, 2, installer.MACHINES[machine])
            data.extend((name + "-" + version).encode("ascii"))
            path = self.source / name
            path.write_bytes(data)
            path.chmod(0o700)
            checks.append(sha256(data).hexdigest())
            request.extend(["--" + name.split("-")[1] + "-sha256", checks[-1]])
        return installer.arguments(request), ".".join(checks)

    def install(self, version, machine="aarch64"):
        request, pair = self.prepared(version, machine)
        self.assertEqual(self.app.apply(request)[0], pair)
        self.assert_pair(pair)
        return pair

    def run_operation(self, operation):
        args = [operation] if operation == "status" else [operation, "--confirm"]
        return self.app.apply(installer.arguments(args))

    def assert_pair(self, pair):
        self.assertEqual(os.readlink(self.app.current), pair)
        for name, expected in zip(installer.PROGRAMS, pair.split(".")):
            path = self.app.current / name
            self.assertEqual(path.stat().st_mode & 0o7777, 0o500)
            self.assertEqual(sha256(path.read_bytes()).hexdigest(), expected)

    def private_state(self):
        state = self.app.state
        state.mkdir(mode=0o700, parents=True)
        (state / "collector").mkdir(mode=0o700)
        for name in ("identity.json", "agent.lock", "collector/ack", "collector/spool.jsonl"):
            path = state / name
            path.write_text("synthetic-" + name)
            path.chmod(0o600)
        return {p: p.read_bytes() for p in state.rglob("*") if p.is_file()}

    def test_manual_lifecycle_retains_queued_events_and_identity(self):
        self.assertEqual(self.run_operation("status"), (None, None))
        self.assertFalse(self.app.base.exists())
        self.assertFalse(self.app.state.exists())
        first = self.install("one")
        self.assertFalse(self.app.state.exists())
        state = self.private_state()
        with self.assertRaisesRegex(installer.Refused, "No previous"):
            self.run_operation("rollback")
        second = self.install("two")
        self.install("two")
        self.assertEqual(self.run_operation("status"), (second, first))
        self.assertEqual(self.run_operation("rollback"), (first, second))
        self.assert_pair(first)
        third = self.install("three")
        self.assertEqual(self.run_operation("status"), (third, first))
        self.assertEqual({p.name for p in self.app.base.iterdir()}, {"current", first, third})
        self.run_operation("remove")
        self.run_operation("remove")
        self.assertFalse(self.app.base.exists())
        self.assertFalse(self.app.unit.exists())
        self.assertEqual({p: p.read_bytes() for p in state}, state)
        self.install("one")
        self.assertEqual({p: p.read_bytes() for p in state}, state)

    def test_static_unit_only_declares_ordinary_manual_run(self):
        self.app.machine = "x86_64"
        self.install("one", "x86_64")
        service = self.app.unit.read_text()
        self.assertIn("ConditionUser=!root", service)
        self.assertIn("ConditionPathExists=%h/.local/state/bluesoc-agent/identity.json", service)
        self.assertIn("Restart=no", service)
        self.assertIn("NoNewPrivileges=yes", service)
        self.assertNotIn("[Install]", service)
        self.assertNotIn("WantedBy", service)
        self.assertEqual([line for line in service.splitlines() if line.startswith("Exec")], [
            'ExecStart="%h/.local/lib/bluesoc-agent/current/bluesoc-agent" run '
            '-state "%h/.local/state/bluesoc-agent"'])
        self.assertEqual(list(self.app.unit.parent.iterdir()), [self.app.unit])

    def test_consent_platform_and_root_guards(self):
        with contextlib.redirect_stderr(io.StringIO()):
            for op in ("recover", "rollback", "remove", "install"):
                with self.assertRaises(SystemExit):
                    installer.arguments([op])
            with self.assertRaises(SystemExit):
                installer.arguments(["remove", "--conf"])
        request, _ = self.prepared("one")
        request.confirm = False
        with self.assertRaisesRegex(installer.Refused, "confirm"):
            self.app.apply(request)
        self.assertFalse((self.home / ".local").exists())
        with mock.patch.object(installer.sys, "platform", "darwin"):
            with self.assertRaisesRegex(installer.Refused, "Linux"):
                installer.check_host()
        with (mock.patch.object(installer.sys, "platform", "linux"),
              mock.patch.object(os, "uname", return_value=mock.Mock(machine="aarch64")),
              mock.patch.object(os, "getuid", return_value=0),
              mock.patch.object(os, "geteuid", return_value=0)):
            with self.assertRaisesRegex(installer.Refused, "ordinary user"):
                installer.check_host()

    def test_reject_wrong_digest_architecture_and_symlinked_input(self):
        old = self.install("one")
        for key in ("agent_sha256", "endpoint_sha256"):
            request, _ = self.prepared("two")
            setattr(request, key, "0" * 64)
            with self.assertRaisesRegex(installer.Refused, "SHA-256 mismatch"):
                self.app.apply(request)
            self.assertFalse(self.app.stage.exists())
            self.assert_pair(old)
        request, _ = self.prepared("two", "x86_64")
        with self.assertRaisesRegex(installer.Refused, "CPU"):
            self.app.apply(request)
        request, _ = self.prepared("two")
        endpoint = self.source / installer.PROGRAMS[1]
        endpoint.rename(self.source / "elsewhere")
        endpoint.symlink_to("elsewhere")
        with self.assertRaisesRegex(installer.Refused, "regular executable"):
            self.app.apply(request)
        self.assert_pair(old)

    def test_tampered_previous_pair_is_not_activated(self):
        old = self.install("one")
        active = self.install("two")
        endpoint = self.app.base / old / installer.PROGRAMS[1]
        endpoint.chmod(0o700)
        endpoint.write_bytes(endpoint.read_bytes() + b"changed")
        with self.assertRaisesRegex(installer.Refused, "SHA-256 mismatch"):
            self.run_operation("rollback")
        self.assert_pair(active)

    def test_no_space_on_second_copy_keeps_prior_pair_and_rollback(self):
        old = self.install("one")
        current = self.install("two")
        request, _ = self.prepared("three")
        sync = os.fsync
        endpoint = self.app.stage / installer.PROGRAMS[1]

        def no_space(fd):
            if endpoint.exists() and os.path.samestat(endpoint.stat(), os.fstat(fd)):
                raise OSError(errno.ENOSPC, "synthetic storage limit")
            sync(fd)

        with mock.patch.object(os, "fsync", no_space):
            with self.assertRaises(OSError) as failure:
                self.app.apply(request)
        self.assertEqual(failure.exception.errno, errno.ENOSPC)
        self.assertEqual(self.run_operation("status"), (current, old))
        self.assert_pair(current)
        self.assertEqual(self.run_operation("rollback"), (old, current))
        self.assert_pair(old)

    def test_prior_activation_link_and_insecure_parent_are_rejected(self):
        wants = self.app.unit.parent / "default.target.wants"
        wants.mkdir(parents=True)
        link = wants / installer.SERVICE
        link.symlink_to(self.app.unit)
        request, _ = self.prepared("one")
        with self.assertRaisesRegex(installer.Refused, "custom activation"):
            self.app.apply(request)
        self.assertTrue(link.is_symlink())
        self.assertFalse(self.app.unit.exists())
        link.unlink()
        self.app.unit.parent.chmod(0o777)
        with self.assertRaisesRegex(installer.Refused, "unsafe permissions"):
            self.app.apply(request)
        self.assertFalse(self.app.unit.exists())

    def test_lock_and_unmanaged_files_block_changes(self):
        current = self.install("one")
        self.private_state()
        with installer.exclusive(self.app.state / "agent.lock"):
            with self.assertRaisesRegex(installer.Refused, "Stop the agent"):
                self.run_operation("remove")
        self.assert_pair(current)
        self.app.unit.write_text("operator-owned unit")
        with self.assertRaisesRegex(installer.Refused, "not managed"):
            self.run_operation("remove")
        self.assertEqual(self.app.unit.read_text(), "operator-owned unit")
        self.app.unit.write_bytes(installer.UNIT)
        self.app.next.symlink_to(self.app.state)
        with self.assertRaisesRegex(installer.Refused, "link"):
            self.run_operation("remove")
        self.assert_pair(current)

    def test_interrupted_update_and_rollback_keep_one_coherent_pair(self):
        first = self.install("one")
        second = self.install("two")
        request, third = self.prepared("three")
        replace = os.replace

        def interrupt(source, target):
            if target == self.app.current:
                raise Interrupted()
            replace(source, target)

        with mock.patch.object(os, "replace", interrupt):
            with self.assertRaises(Interrupted):
                self.app.apply(request)
        self.assert_pair(second)
        with self.assertRaisesRegex(installer.Refused, "Incomplete"):
            self.run_operation("status")
        self.assertEqual(self.run_operation("recover"), (second, first))
        self.assertFalse((self.app.base / third).exists())
        with mock.patch.object(os, "replace", interrupt):
            with self.assertRaises(Interrupted):
                self.run_operation("rollback")
        self.assertEqual(self.run_operation("recover"), (second, first))
        with mock.patch.object(self.app, "reconcile", side_effect=Interrupted):
            with self.assertRaises(Interrupted):
                self.app.apply(request)
        self.assert_pair(third)
        self.assertEqual(self.run_operation("recover"), (third, second))
        self.assertFalse((self.app.base / first).exists())
        self.run_operation("rollback")
        self.assert_pair(second)

    def test_interrupted_first_install_and_removal(self):
        request, pair = self.prepared("one")
        write = installer.write_new

        def interrupt(path, data):
            if path == self.app.unit_stage:
                write(path, data[:6])
                raise Interrupted()
            write(path, data)

        with mock.patch.object(installer, "write_new", interrupt):
            with self.assertRaises(Interrupted):
                self.app.apply(request)
        self.assertFalse(self.app.unit.exists())
        self.assertEqual(self.run_operation("recover"), (pair, None))
        self.assertEqual(self.app.unit.read_bytes(), installer.UNIT)
        retained = self.private_state()
        with mock.patch.object(self.app, "reconcile", side_effect=Interrupted):
            with self.assertRaises(Interrupted):
                self.run_operation("remove")
        self.assertFalse(os.path.lexists(self.app.current))
        self.assertEqual(self.run_operation("recover"), (None, None))
        self.assertFalse(self.app.unit.exists())
        self.assertFalse(self.app.base.exists())
        self.assertEqual({p: p.read_bytes() for p in retained}, retained)


if __name__ == "__main__":
    unittest.main()
