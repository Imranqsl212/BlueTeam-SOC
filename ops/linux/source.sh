#!/bin/sh
# From a clean reviewed Git checkout root, with Python 3. No network required.
set -eu
export LC_ALL=C LANG=C LC_CTYPE=C
python3 -I -B - "$@" <<'PY'
import fcntl
import gzip
import hashlib
import errno
import io
import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile

args = sys.argv[1:]
if args not in ([], ["--list"]):
    raise SystemExit("usage: sh ops/linux/source.sh [--list]")

# Use the Linux runner's source roots. In directories, add only source code,
# public documentation and specific reviewed fixtures. In particular, never
# archive arbitrary JSON, logs, screenshots or databases from the checkout.
paths = subprocess.check_output(["sh", "ops/linux/snapshot.sh", ".", "--paths"])
roots = [Path(os.fsdecode(p)) for p in paths.split(b"\0") if p]
extras = set("""
ops/install/lite.ps1 tests/windows/lite.ps1
ops/protection/blue-lab
ops/protection/gateway/linux/blue-gateway-lab
ops/service-inbox/blue-inbox.service
ops/service-input/agent.service
ops/service-input/bluesoc-service
ops/service-vps/blue-soc-vps.service
docs/benchmark.txt
docs/demo/index.html docs/screenshots/walkthrough.gif
docs/screenshots/case.mp4 docs/screenshots/case.en.srt docs/screenshots/case.ru.srt
docs/brand/mark-dark.svg docs/brand/mark-light.svg docs/brand/icon.svg
docs/release-gates.json
docs/support-matrix.json
docs/contributing/testdata/print-preview/events.jsonl
docs/contributing/testdata/print-preview/expected.json
docs/contributing/testdata/print-preview/rule.yml
internal/app/lessons/authentication.jsonl internal/app/lessons/maintenance.jsonl
internal/app/lessons/keys.json internal/app/lessons/questions.json
internal/readers/testdata/auth.log internal/readers/testdata/cloudtrail.jsonl
internal/readers/testdata/endpoint.jsonl
internal/readers/testdata/suricata.jsonl internal/readers/testdata/sysmon.jsonl
internal/readers/testdata/wazuh.jsonl internal/readers/testdata/zeek.jsonl
ops/artifacts/.gitignore ops/artifacts/example/notice.yar ops/artifacts/example/review.jsonl
ops/artifacts/example/synthetic.txt ops/evtx/.gitignore ops/evtx/testdata/projected.jsonl
ops/requirements.txt testdata/held-out/events.jsonl testdata/third-export/events.jsonl
testdata/third-export/rule-a.yml testdata/third-export/rule-b.yml
tests/oracle/held-out.json tests/oracle/third-export.json web/src/intel/illustrative.json
""".split())
service_fixtures = {
    "internal/serviceinput/testdata/cloudflare.jsonl": "6d6df9adb9ca4b5456ac1f4a9b9e88cd734e251e71457fc89e265288bb961c90",
    "internal/serviceinput/testdata/app.jsonl": "49ceb01a6cec9b38f259b64f50eea48b395894dc0647415cae38c2d4a8d8616f",
    "internal/serviceinput/testdata/cloudtrail.jsonl": "211e138f29ffa08af3d907c41e57bc453fd803a85d0f46174316a0b93b00adc6",
    "internal/serviceinput/testdata/docker.jsonl": "369bb306f5a1e1d3798c4b0e8891090f0687a090b6353c49eef864ffbb9e94c5",
    "internal/serviceinput/testdata/linux.jsonl": "7bbee6727e850d6f0105e0a3b620c9e865630aedc7a3f3bcb5fe212a0d6d7664",
    "internal/serviceinput/testdata/nginx.jsonl": "5df7da780d0ab107fd545635f7d63b7fe2127705b129291879281b5e9543eb3d",
}
extras.update(service_fixtures)
for name in """
academy comparison data investigation reopened review search team-notes team-review
enrollment decision-evidence report missed raw saved trace passed
administration-access administration-audit administration-retention-preview
""".split():
    extras.add("docs/screenshots/" + name + ".png")

sources = {".go", ".rs", ".toml", ".lock", ".ts", ".tsx", ".mjs", ".css", ".py", ".sh", ".md", ".yml", ".yaml", ".LICENSE", ".NOTICE"}
revision_member = Path("SOURCE_REVISION")
max_member_bytes = 32 * 1024 * 1024
max_payload_bytes = 128 * 1024 * 1024
max_archive_bytes = 64 * 1024 * 1024

# The Git index is the reviewed publication inventory and content source.
# Untracked files and working-tree bytes never enter the candidate.
index_output = subprocess.check_output(["git", "ls-files", "--stage", "-z", "--"])
index = {}
for record in index_output.split(b"\0"):
    if not record:
        continue
    metadata, separator, raw_name = record.partition(b"\t")
    fields = metadata.split()
    if not separator or len(fields) != 3 or fields[2] != b"0":
        raise SystemExit("Resolve malformed or unmerged Git index entries before packaging")
    mode = fields[0].decode("ascii")
    object_id = fields[1].decode("ascii")
    path = Path(os.fsdecode(raw_name))
    if path.is_absolute() or ".." in path.parts or "\\" in str(path):
        raise SystemExit("The Git index contains an unsafe path")
    if path in index:
        raise SystemExit("The Git index contains a duplicate path")
    index[path] = (mode, object_id)
tracked = set(index)
if not index:
    raise SystemExit("A reviewed Git index is required for source packaging")

source_revision = subprocess.check_output(
    ["git", "rev-parse", "--verify", "HEAD"], text=True
).strip()
if len(source_revision) not in {40, 64} or any(
    character not in "0123456789abcdef" for character in source_revision
):
    raise SystemExit("A valid reviewed Git revision is required for source packaging")

def require_stable_git_state():
    if subprocess.check_output(
        ["git", "rev-parse", "--verify", "HEAD"], text=True
    ).strip() != source_revision:
        raise SystemExit("Git HEAD changed during source packaging")
    for command in (
        ["git", "diff", "--quiet", "--exit-code", "--"],
        ["git", "diff", "--cached", "--quiet", "--exit-code", "--"],
    ):
        if subprocess.run(command, check=False).returncode != 0:
            raise SystemExit("Commit every tracked change before source packaging")

require_stable_git_state()

root_directories = [root for root in roots if any(root in path.parents for path in tracked)]
root_files = set(roots).difference(root_directories)
members = set()
# Keep draft announcements and starter issues out of the public copy.
for path in tracked:
    if str(path) in {"docs/launch-draft.md", "docs/starter-issues.md"}:
        continue
    explicit_root = path in root_files
    in_reviewed_root = any(path == root or root in path.parents for root in root_directories)
    if not explicit_root and not in_reviewed_root:
        continue
    if not explicit_root and str(path) not in extras and (path.name.startswith(".") or path.suffix not in sources):
        continue
    mode, _ = index[path]
    if mode not in {"100644", "100755"}:
        raise SystemExit(f"A reviewed source path is not a regular Git blob: {path}")
    members.add(path)

if not extras.issubset(map(str, members)) or Path("ops/team/demo.mjs") not in members:
    raise SystemExit("Required Team files or reviewed fixtures are missing")
if revision_member in index:
    raise SystemExit("SOURCE_REVISION is generated by the release packager and must not be tracked")
members.add(revision_member)

def index_blob(path):
    content = subprocess.check_output(["git", "cat-file", "blob", index[path][1]])
    if len(content) > max_member_bytes:
        raise SystemExit(f"A reviewed source member exceeds the byte limit: {path}")
    return content

def sha256_file(path):
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for chunk in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()

for name, expected in service_fixtures.items():
    if hashlib.sha256(index_blob(Path(name))).hexdigest() != expected:
        raise SystemExit(f"Review the changed synthetic service fixture before packaging: {name}")

auth = Path("internal/readers/testdata/auth.log")
if hashlib.sha256(index_blob(auth)).hexdigest() != "cbff88a676d6a305259a742bd5aede1edcc56f96c3a7dc59f3c6e1521a9d79e3":
    raise SystemExit("Review the synthetic auth.log fixture before packaging")

if args == ["--list"]:
    for path in sorted(members):
        sys.stdout.buffer.write(os.fsencode(str(path)) + b"\0")
    raise SystemExit(0)

release = Path("release")
if release.is_symlink():
    raise SystemExit("Use a local release directory")
release.mkdir(exist_ok=True)
archive = release / "blue-soc-source.tar.gz"
checksum_path = release / (archive.name + ".sha256")
lock_path = release / ".blue-soc-source.lock"
latest_previous_path = release / ".blue-soc-previous-source-latest"

def fsync_path(candidate, allow_unsupported=False):
    descriptor = None
    try:
        descriptor = os.open(candidate, os.O_RDONLY)
        os.fsync(descriptor)
    except OSError as error:
        if not allow_unsupported or error.errno not in {
            errno.EINVAL,
            errno.ENOTSUP,
            errno.EBADF,
            errno.EISDIR,
        }:
            raise
    finally:
        if descriptor is not None:
            os.close(descriptor)

def acquire_source_lock():
    flags = os.O_RDWR | os.O_CREAT
    if hasattr(os, "O_NOFOLLOW"):
        flags |= os.O_NOFOLLOW
    descriptor = os.open(lock_path, flags, 0o600)
    try:
        metadata = os.fstat(descriptor)
        if (
            not stat.S_ISREG(metadata.st_mode)
            or metadata.st_nlink != 1
            or metadata.st_uid != os.getuid()
            or metadata.st_mode & 0o077
        ):
            raise RuntimeError("Source package lock must be one private ordinary file")
        try:
            fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as error:
            raise RuntimeError("Source package build already running") from error
        os.ftruncate(descriptor, 0)
        os.write(descriptor, f"{os.getpid()}\n".encode("ascii"))
        os.fsync(descriptor)
        fsync_path(release, allow_unsupported=True)
        return descriptor
    except BaseException:
        os.close(descriptor)
        raise

def release_source_lock(descriptor):
    try:
        fcntl.flock(descriptor, fcntl.LOCK_UN)
    finally:
        os.close(descriptor)

def validate_pair(candidate_archive, candidate_checksum):
    for candidate in (candidate_archive, candidate_checksum):
        metadata = candidate.lstat()
        if not stat.S_ISREG(metadata.st_mode) or metadata.st_nlink != 1 or metadata.st_size == 0:
            raise RuntimeError(f"Source package member is not one nonempty ordinary file: {candidate}")
    if candidate_archive.stat().st_size > max_archive_bytes:
        raise RuntimeError(f"Source package exceeds its byte limit: {candidate_archive}")
    candidate_digest = sha256_file(candidate_archive)
    expected = f"{candidate_digest}  {archive}\n"
    if candidate_checksum.read_text(encoding="ascii") != expected:
        raise RuntimeError(f"Source package checksum does not match {candidate_archive}")
    return candidate_digest

def read_latest_previous():
    if not latest_previous_path.exists() and not latest_previous_path.is_symlink():
        return None
    metadata = latest_previous_path.lstat()
    if not stat.S_ISREG(metadata.st_mode) or metadata.st_nlink != 1:
        raise RuntimeError("Latest previous source marker must be one ordinary file")
    marker = latest_previous_path.read_text(encoding="ascii")
    if len(marker) != 65 or not marker.endswith("\n"):
        raise RuntimeError("Latest previous source marker is invalid")
    digest = marker[:-1]
    if any(character not in "0123456789abcdef" for character in digest):
        raise RuntimeError("Latest previous source marker is invalid")
    return digest

def write_latest_previous(candidate_digest):
    if latest_previous_path.exists() or latest_previous_path.is_symlink():
        metadata = latest_previous_path.lstat()
        if not stat.S_ISREG(metadata.st_mode) or metadata.st_nlink != 1:
            raise RuntimeError("Latest previous source marker must be one ordinary file")
    descriptor, temporary_name = tempfile.mkstemp(
        prefix=".blue-soc-previous-source-latest-", dir=release
    )
    temporary = Path(temporary_name)
    try:
        os.fchmod(descriptor, 0o600)
        os.write(descriptor, f"{candidate_digest}\n".encode("ascii"))
        os.fsync(descriptor)
        os.close(descriptor)
        descriptor = None
        os.replace(temporary, latest_previous_path)
        fsync_path(release, allow_unsupported=True)
    finally:
        if descriptor is not None:
            os.close(descriptor)
        if temporary.exists():
            temporary.unlink()

def recover_interrupted_pair():
    has_archive = archive.exists()
    has_checksum = checksum_path.exists()
    if not has_archive and not has_checksum:
        return
    try:
        if has_archive != has_checksum:
            raise RuntimeError("Current source package pair is incomplete")
        validate_pair(archive, checksum_path)
        return
    except (OSError, RuntimeError, UnicodeError) as current_error:
        prefix = ".blue-soc-previous-source-"
        candidates = [
            directory
            for directory in release.glob(prefix + "*")
            if len(directory.name.removeprefix(prefix)) == 64
            and all(character in "0123456789abcdef" for character in directory.name.removeprefix(prefix))
            and directory.is_dir()
            and not directory.is_symlink()
        ]
        candidates.sort(key=lambda directory: (directory.stat().st_mtime_ns, directory.name), reverse=True)
        latest_digest = read_latest_previous()
        if latest_digest is not None:
            latest_directory = release / f"{prefix}{latest_digest}"
            candidates = [latest_directory] + [
                directory for directory in candidates if directory != latest_directory
            ]
        for directory in candidates:
            previous_archive = directory / archive.name
            previous_checksum = directory / checksum_path.name
            try:
                validate_pair(previous_archive, previous_checksum)
                for current in (archive, checksum_path):
                    if current.exists() or current.is_symlink():
                        current.unlink()
                shutil.copy2(previous_archive, archive)
                shutil.copy2(previous_checksum, checksum_path)
                fsync_path(archive)
                fsync_path(checksum_path)
                fsync_path(release, allow_unsupported=True)
                validate_pair(archive, checksum_path)
                return
            except (OSError, RuntimeError, UnicodeError):
                continue
        for current in (archive, checksum_path):
            if current.exists() or current.is_symlink():
                current.unlink()
        fsync_path(release, allow_unsupported=True)
        if archive.exists() or checksum_path.exists():
            raise current_error
        return

def preserve_previous_pair(candidate_digest):
    directory = release / f".blue-soc-previous-source-{candidate_digest}"
    previous_archive = directory / archive.name
    previous_checksum = directory / checksum_path.name
    if directory.exists() or directory.is_symlink():
        if directory.is_symlink() or not directory.is_dir():
            raise RuntimeError("Previous source package directory must be one ordinary directory")
        if validate_pair(previous_archive, previous_checksum) != candidate_digest:
            raise RuntimeError("Preserved source package digest changed")
        write_latest_previous(candidate_digest)
        return
    staging = Path(tempfile.mkdtemp(prefix=f".blue-soc-previous-source-stage-{candidate_digest}-", dir=release))
    try:
        staged_archive = staging / archive.name
        staged_checksum = staging / checksum_path.name
        shutil.copy2(archive, staged_archive)
        shutil.copy2(checksum_path, staged_checksum)
        if validate_pair(staged_archive, staged_checksum) != candidate_digest:
            raise RuntimeError("Preserved source package digest changed")
        fsync_path(staged_archive)
        fsync_path(staged_checksum)
        fsync_path(staging, allow_unsupported=True)
        os.replace(staging, directory)
        fsync_path(release, allow_unsupported=True)
        write_latest_previous(candidate_digest)
    finally:
        if staging.exists():
            shutil.rmtree(staging, ignore_errors=True)

lock_descriptor = acquire_source_lock()
scratch = None
cleanup_scratch = True
try:
    recover_interrupted_pair()
    scratch = Path(tempfile.mkdtemp(prefix=".blue-soc-source-", dir=release))
    packed = scratch / archive.name
    with packed.open("wb") as raw, gzip.GzipFile(filename="", fileobj=raw, mode="wb", mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w", format=tarfile.USTAR_FORMAT) as tar:
            payload_bytes = 0
            for path in sorted(members):
                if path == revision_member:
                    mode = "100644"
                    content = f"{source_revision}\n".encode("ascii")
                else:
                    mode, _ = index[path]
                    content = index_blob(path)
                payload_bytes += len(content)
                if payload_bytes > max_payload_bytes:
                    raise SystemExit("Reviewed source payload exceeds its aggregate byte limit")
                # Construct fresh metadata to exclude host owner, times and extended attributes.
                header = tarfile.TarInfo(str(path))
                header.mode = 0o755 if mode == "100755" else 0o644
                header.size = len(content)
                tar.addfile(header, io.BytesIO(content))
    if packed.stat().st_size > max_archive_bytes:
        raise SystemExit("Compressed source archive exceeds its byte limit")
    require_stable_git_state()
    digest = sha256_file(packed)
    checksum = scratch / (archive.name + ".sha256")
    checksum.write_text(f"{digest}  {archive}\n", encoding="ascii")
    fsync_path(packed)
    fsync_path(checksum)
    fsync_path(scratch, allow_unsupported=True)
    had_archive = archive.exists()
    had_checksum = checksum_path.exists()
    if had_archive != had_checksum:
        raise SystemExit("Refusing to replace an incomplete previous source archive pair")
    previous_archive = scratch / (archive.name + ".previous")
    previous_checksum = scratch / (archive.name + ".sha256.previous")
    if had_archive:
        for previous in (archive, checksum_path):
            metadata = previous.lstat()
            if not stat.S_ISREG(metadata.st_mode) or metadata.st_nlink != 1:
                raise SystemExit(f"Previous source package member is not one ordinary file: {previous}")
        shutil.copy2(archive, previous_archive)
        shutil.copy2(checksum_path, previous_checksum)
        preserve_previous_pair(validate_pair(archive, checksum_path))
    try:
        os.replace(packed, archive)
        if os.environ.get("BLUESOC_TEST_FAIL_AFTER_SOURCE_ARCHIVE_REPLACE") == "1":
            raise OSError("injected source archive pair replacement failure")
        os.replace(checksum, checksum_path)
        fsync_path(archive)
        fsync_path(checksum_path)
        fsync_path(release, allow_unsupported=True)
    except BaseException:
        try:
            if had_archive:
                os.replace(previous_archive, archive)
                os.replace(previous_checksum, checksum_path)
                fsync_path(archive)
                fsync_path(checksum_path)
            else:
                archive.unlink(missing_ok=True)
                checksum_path.unlink(missing_ok=True)
            fsync_path(release, allow_unsupported=True)
        except BaseException as recovery_error:
            cleanup_scratch = False
            raise RuntimeError(f"Source archive rollback failed; recovery files remain in {scratch}") from recovery_error
        raise
finally:
    if cleanup_scratch and scratch is not None:
        shutil.rmtree(scratch, ignore_errors=True)
    release_source_lock(lock_descriptor)
print(f"{archive} ({len(members)} regular files) SHA-256 {digest}")
PY
