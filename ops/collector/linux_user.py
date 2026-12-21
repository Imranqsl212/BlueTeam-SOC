"""Install a prepared pair for one Linux user. Never run either executable."""

import argparse
from contextlib import contextmanager, ExitStack
import fcntl
from hashlib import sha256
import os
from pathlib import Path
import pwd
import re
import stat
import struct
import sys


NAME = "bluesoc-agent"
PROGRAMS = (NAME, "bluesoc-endpoint")
SERVICE = NAME + ".service"
LOCATIONS = ("User files: ~/.local/lib/bluesoc-agent and "
             "~/.config/systemd/user/bluesoc-agent.service. "
             "The installation retains one previous pair. "
             "It never deletes ~/.local/state/bluesoc-agent.")
MACHINES = {"aarch64": 183, "x86_64": 62}
PAIR = re.compile(r"[a-f0-9]{64}\.[a-f0-9]{64}")
MAX_BYTES = 256 << 20
UNIT = b"""# Blue SOC per-user collector. Manual start only.
[Unit]
Description=Blue SOC endpoint delivery
ConditionUser=!root
ConditionPathExists=%h/.local/state/bluesoc-agent/identity.json

[Service]
Type=exec
ExecStart="%h/.local/lib/bluesoc-agent/current/bluesoc-agent" run -state "%h/.local/state/bluesoc-agent"
UMask=0077
NoNewPrivileges=yes
LimitCORE=0
Restart=no
TimeoutStopSec=15s
KillMode=control-group
"""


class Refused(Exception):
    pass


def require(condition, message):
    if not condition:
        raise Refused(message)


def check_host():
    require(sys.platform == "linux" and os.uname().machine in MACHINES,
            "Requires Linux x86-64 or ARM64.")
    require(os.getuid() == os.geteuid() != 0, "Run as the intended ordinary user, without sudo.")
    home = Path(pwd.getpwuid(os.getuid()).pw_dir)
    require(home.is_absolute() and home != Path("/") and home.resolve(strict=True) == home
            and os.environ.get("HOME") == str(home), "Use the account's real home directory.")
    require(os.environ.get("XDG_CONFIG_HOME") in (None, "", str(home / ".config")),
            "A custom systemd user configuration directory is unsupported.")
    return home, os.uname().machine


def directory(path, private=False):
    info = path.lstat()
    require(stat.S_ISDIR(info.st_mode) and info.st_uid == os.getuid()
            and not info.st_mode & (0o077 if private else 0o022),
            "Expected an owned directory without symlinks or unsafe permissions.")


def regular(path):
    info = path.lstat()
    require(stat.S_ISREG(info.st_mode) and info.st_uid == os.getuid()
            and info.st_nlink == 1 and not info.st_mode & 0o077,
            "Expected an owner-only managed file without links.")
    return info


def sync(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def ensure(home, path, create, private=False):
    parent = home
    for part in path.relative_to(home).parts:
        child = parent / part
        if not os.path.lexists(child):
            if not create:
                return False
            child.mkdir(mode=0o700)
            sync(parent)
        directory(child, private and child == path)
        parent = child
    return True


@contextmanager
def exclusive(path, is_dir=False):
    flags = os.O_DIRECTORY if is_dir else os.O_NONBLOCK
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | flags)
    try:
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise Refused("Stop the agent and finish any other installation first.") from None
        yield
    finally:
        os.close(fd)


def write_new(path, data):
    with path.open("xb") as f:
        os.fchmod(f.fileno(), 0o600)
        f.write(data)
        f.flush()
        os.fsync(f.fileno())


def binary(path, machine, expected, dest=None):
    # Copy and hash one open file. Never probe a new executable by running it.
    original = path.lstat()
    require(stat.S_ISREG(original.st_mode) and original.st_mode & 0o111
            and 64 <= original.st_size <= MAX_BYTES, "Expected a regular executable up to 256 MiB.")
    digest = sha256()
    with ExitStack() as stack:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        stream = stack.enter_context(os.fdopen(fd, "rb"))
        require(os.path.samestat(original, os.fstat(fd)), "Input changed during verification.")
        header = stream.read(64)
        require(len(header) == 64 and header.startswith(b"\x7fELF\x02\x01\x01")
                and header[7] in (0, 3) and struct.unpack_from("<H", header, 16)[0] in (2, 3)
                and struct.unpack_from("<H", header, 18)[0] == MACHINES[machine],
                "Expected a 64-bit Linux executable for this CPU.")
        stream.seek(0)
        out = stack.enter_context(dest.open("xb")) if dest else None
        if out:
            os.fchmod(out.fileno(), 0o600)
        total = 0
        while chunk := stream.read(1 << 20):
            total += len(chunk)
            require(total <= original.st_size, "Input grew during verification.")
            digest.update(chunk)
            if out:
                out.write(chunk)
        require(total == original.st_size and digest.hexdigest() == expected,
                "SHA-256 mismatch. Check the trusted digests and both local executables.")
        if out:
            os.fchmod(out.fileno(), 0o500)
            out.flush()
            os.fsync(out.fileno())


class Installation:
    def __init__(self, home, machine):
        self.home = home
        self.machine = machine
        self.base = home / ".local/lib" / NAME
        self.unit = home / ".config/systemd/user" / SERVICE
        self.unit_stage = self.unit.with_name("." + SERVICE + ".pending")
        self.state = home / ".local/state" / NAME
        self.current = self.base / "current"
        self.next = self.base / ".next"
        self.stage = self.base / ".stage"

    def inspect(self):
        # Never replace an existing operator unit, override, activation link
        # or an unrecognized file in the managed tree.
        if os.path.lexists(self.unit):
            require(regular(self.unit).st_size == len(UNIT) and self.unit.read_bytes() == UNIT,
                    "The user service is not managed by this installer.")
        if os.path.lexists(self.unit_stage):
            require(regular(self.unit_stage).st_size <= len(UNIT)
                    and UNIT.startswith(self.unit_stage.read_bytes()), "Unexpected unit staging file.")
        units = self.unit.parent
        require(not os.path.lexists(units / (SERVICE + ".d"))
                and not any(units.glob("*.wants/" + SERVICE))
                and not any(units.glob("*.requires/" + SERVICE)),
                "Remove custom activation links or overrides before changing this service.")
        active = None
        for path in self.base.iterdir():
            if path in (self.current, self.next):
                require(path.is_symlink() and PAIR.fullmatch(os.readlink(path)),
                        "Invalid active or pending link.")
                if path == self.current:
                    active = os.readlink(path)
            else:
                require(path == self.stage or PAIR.fullmatch(path.name),
                        "Unknown file in the installation directory.")
                directory(path, private=True)
                for item in path.iterdir():
                    require(item.name in (*PROGRAMS, "previous", ".previous"),
                            "Unknown file in a managed pair.")
                    regular(item)
        return active

    def verify(self, name):
        path = self.base / name
        for filename, digest in zip(PROGRAMS, name.split(".")):
            binary(path / filename, self.machine, digest)
        marker = path / "previous"
        require(regular(marker).st_size in (0, 129), "Invalid rollback record.")
        previous = marker.read_text(encoding="ascii")
        require(not previous or (previous != name and PAIR.fullmatch(previous)),
                "Invalid rollback target.")
        return previous or None

    def prune(self, keep):
        self.next.unlink(missing_ok=True)
        for path in self.base.iterdir():
            if path == self.current:
                continue
            if path.name in keep:
                (path / ".previous").unlink(missing_ok=True)
                continue
            for item in path.iterdir():
                item.unlink()
            path.rmdir()
        sync(self.base)

    def switch(self, target, old):
        # Only the inactive pair's rollback record changes. A single durable
        # symlink replacement commits the new pair and its rollback target.
        folder = self.base / target
        write_new(folder / ".previous", (old or "").encode("ascii"))
        os.replace(folder / ".previous", folder / "previous")
        sync(folder)
        self.next.symlink_to(target)
        os.replace(self.next, self.current)
        sync(self.base)

    def reconcile(self, active, previous):
        self.unit_stage.unlink(missing_ok=True)
        if active:
            if not self.unit.exists():
                ensure(self.home, self.unit.parent, True)
                write_new(self.unit_stage, UNIT)
                os.replace(self.unit_stage, self.unit)
                sync(self.unit.parent)
        elif self.unit.parent.exists():
            self.unit.unlink(missing_ok=True)
            sync(self.unit.parent)
        self.prune({active, previous})
        if not active:
            self.base.rmdir()
            sync(self.base.parent)

    def apply(self, request):
        action = request.action
        create = action == "install"
        require(action == "status" or request.confirm,
                "Review --help and pass --confirm to change the current user's installation.")
        if create:
            target = request.agent_sha256.lower() + "." + request.endpoint_sha256.lower()
            require(PAIR.fullmatch(target), "Supply both trusted 64-digit SHA-256 values.")
        directory(self.home)
        if not ensure(self.home, self.base.parent, create):
            require(action != "rollback", "No previous pair is available.")
            return None, None
        with ExitStack() as stack:
            stack.enter_context(exclusive(self.base.parent, is_dir=True))
            if not ensure(self.home, self.base, create, private=True):
                require(action != "rollback", "No previous pair is available.")
                return None, None
            ensure(self.home, self.unit.parent, create)
            active = self.inspect()
            if action != "status" and ensure(self.home, self.state, False, private=True):
                lock = self.state / "agent.lock"
                if os.path.lexists(lock):
                    regular(lock)
                    stack.enter_context(exclusive(lock))
            if action == "remove":
                # This is the removal commit point. Recovery finishes cleanup.
                self.current.unlink(missing_ok=True)
                sync(self.base)
                self.reconcile(None, None)
                return None, None
            previous = self.verify(active) if active else None
            if previous:
                self.verify(previous)
            if action == "status":
                expected = {"current", active, previous} - {None} if active else set()
                require(bool(active) == self.unit.exists() and not self.unit_stage.exists()
                        and {p.name for p in self.base.iterdir()} == expected
                        and not any((self.base / p / ".previous").exists()
                                    for p in (active, previous) if p),
                        "Incomplete installation. Run recover.")
                return active, previous
            if action == "rollback":
                require(previous, "No previous pair is available.")
            self.prune({active, previous})
            if create:
                self.stage.mkdir(mode=0o700)
                try:
                    for filename, digest in zip(PROGRAMS, target.split(".")):
                        binary(request.source / filename, self.machine, digest, self.stage / filename)
                except (OSError, Refused):
                    self.prune({active, previous})
                    raise
                if target not in (active, previous):
                    sync(self.stage)
                    self.stage.rename(self.base / target)
                    sync(self.base)
            elif action == "rollback":
                target = previous
            else:
                target = active
            if target != active:
                self.switch(target, active)
                previous, active = active, target
            self.reconcile(active, previous)
            return active, previous


def arguments(argv):
    parser = argparse.ArgumentParser(
        description="Manage a manual-start systemd user service for Minimal or Custom grants. "
        "No downloads, enrollment, service control or automatic start. "
        "When explicitly started, the agent contacts the enrolled receiver, delivers buffered "
        "events and samples device health every five seconds without extra collection sources. "
        "Stop the agent before changes. Removal keeps identity and pending events.",
        epilog=LOCATIONS,
        allow_abbrev=False)
    actions = parser.add_subparsers(dest="action", required=True)
    for op, help_text in (
        ("install", "Install or update from a directory containing bluesoc-agent and bluesoc-endpoint."),
        ("status", "Verify and show active and rollback SHA-256 pairs."),
        ("recover", "Finish an interrupted switch or removal and discard uncommitted files."),
        ("rollback", "Swap the complete active and previous verified pairs."),
        ("remove", "Remove the unit and programs only. Keep ~/.local/state/bluesoc-agent."),
    ):
        sub = actions.add_parser(op, help=help_text, description=help_text, epilog=LOCATIONS,
                                 allow_abbrev=False)
        if op == "install":
            sub.add_argument("--source", type=Path, required=True)
            for label in ("agent", "endpoint"):
                sub.add_argument("--" + label + "-sha256", required=True,
                                 help="Expected digest obtained separately from a trusted source.")
        if op != "status":
            sub.add_argument("--confirm", action="store_true", required=True,
                             help="Authorize this change for the current user only.")
    return parser.parse_args(argv)


def main(argv):
    request = arguments(argv)
    try:
        os.umask(0o077)
        active, previous = Installation(*check_host()).apply(request)
    except (Refused, OSError, UnicodeError, KeyError) as err:
        detail = str(err) if isinstance(err, Refused) else "Check file types, permissions and free space."
        print(detail, "No service was started. Use recover after an interruption.", file=sys.stderr)
        return 1
    print("Active pair (agent.endpoint)", active or "none")
    print("Rollback pair (agent.endpoint)", previous or "none")
    if request.action != "status":
        print("Run systemctl --user daemon-reload manually. Agent data is retained.")
    if active:
        print("Use a Minimal or Custom grant. No process inventory or optional sources are enabled.")
        print('For a new device, pipe the grant to ~/.local/lib/bluesoc-agent/current/bluesoc-agent '
              'enroll -state "$HOME/.local/state/bluesoc-agent" -grant -')
        print("Start only after consent with systemctl --user start bluesoc-agent.service")
        print("Stop with systemctl --user stop bluesoc-agent.service")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
