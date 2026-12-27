"""Build a pinned Windows Lite ZIP and installer from one clean Git revision.

Requires Python 3.11+, Git and Go with go version -m -json. Run from the
repository root. The program under inspection is never executed.
"""
import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import re
import stat
import struct
import subprocess
import sys
import tempfile
import zipfile

ZIP = "blue-soc-lite-windows-amd64.zip"
INSTALLER = "install-windows.ps1"
COMMAND = "one-command.txt"
TEMPLATE = "ops/install/lite.ps1"
ATTRIBUTION = ["LICENSE", "NOTICE", "third_party/yaml.NOTICE"] + [
    f"third_party/{name}.LICENSE"
    for name in ("go", "go-sqlite3", "lib-pq", "lucide-react", "react",
                 "react-dom", "scheduler", "yaml")
]
GUIDE = "ops/windows/RUN.md"


def require(ok, message):
    if not ok:
        raise ValueError(message)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def checksums(files):
    return "".join(f"{digest(files[name])}  {name}\n" for name in sorted(files)).encode("ascii")


def regular(path, limit):
    info = path.lstat()
    require(stat.S_ISREG(info.st_mode) and info.st_nlink == 1
            and not getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT
            and 0 < info.st_size <= limit, "Expected a bounded regular file without links.")
    with path.open("rb") as source:
        require(os.path.samestat(os.fstat(source.fileno()), info), "Input changed before read.")
        data = source.read(limit + 1)
        after = os.fstat(source.fileno())
        require(len(data) == info.st_size == after.st_size and os.path.samestat(info, path.lstat())
                and info.st_mtime_ns == after.st_mtime_ns, "Input changed during read.")
    return data


def check_executable(data, info, revision):
    require(len(data) >= 512 and data[:2] == b"MZ", "Expected a Windows executable.")
    offset = struct.unpack_from("<I", data, 60)[0]
    require(64 <= offset <= len(data) - 112 and data[offset:offset + 6] == b"PE\0\0\x64\x86"
            and data[offset + 24:offset + 26] == b"\x0b\x02",
            "Expected Windows x64 PE32+.")
    settings = {setting["Key"]: setting["Value"] for setting in info["Settings"]}
    required = {"GOOS": "windows", "GOARCH": "amd64", "CGO_ENABLED": "1",
                "-trimpath": "true", "vcs": "git", "vcs.revision": revision,
                "vcs.modified": "false"}
    require(info["Path"] == "bluesoc" and required.items() <= settings.items()
            and any(dep["Path"] == "github.com/mattn/go-sqlite3" for dep in info["Deps"]),
            "Expected the CGO Lite executable from the clean source revision.")

    lowered = data.lower()
    for marker in (b"/" + b"users/", b"/" + b"home/", b"/var/" + b"folders/",
                   b"/private/" + b"tmp/", b":\\users" + b"\\", b":/users" + b"/"):
        require(marker not in lowered, "A host directory was found in the executable.")


def archive(records):
    members = {"app/" + k: v for k, v in records.items()}
    members["app/SHA256SUMS"] = checksums(records)
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as package:
        for name, data in sorted(members.items()):
            entry = zipfile.ZipInfo(name, (1980, 1, 1, 0, 0, 0))
            entry.create_system = 3
            mode = 0o755 if name.endswith(".exe") else 0o644
            entry.external_attr = (stat.S_IFREG | mode) << 16
            package.writestr(entry, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=6)
    with zipfile.ZipFile(buf) as copy:
        require(copy.namelist() == sorted(members), "Unexpected archive contents.")
        for name, data in members.items():
            require(copy.read(name) == data, "Archive read-back failed.")
    return buf.getvalue()


def offline_scripts(template, checksum):
    """Reuse Lite's checks and launch path with a strictly local ZIP."""
    require(re.fullmatch("[0-9a-f]{64}", checksum), "Expected a SHA-256.")
    text = template.decode("ascii").replace("\r\n", "\n")
    require(text.count("@ZIP_SHA256@") == text.count("@RELEASE_TAG@") == 1,
            "Invalid installer placeholders.")
    text = text.replace("@ZIP_SHA256@", checksum)
    header, sep, rest = text.partition("$Url = ")
    require(sep and "@RELEASE_TAG@" in rest.partition("\n")[0],
            "Expected the pinned download URL.")
    text = header + rest.partition("\n")[2]
    before, sep, rest = text.partition("    if ($Archive) {\n")
    source, branch, rest = rest.partition("    } else {\n")
    download, end, after = rest.partition("    }\n")
    require(sep and branch and end and download.strip().startswith("Invoke-WebRequest ")
            and "[IO.File]::Copy(" in source and "Get-FileHash" in after
            and "Expand-Archive" in after and "::Move(" in after,
            "Expected the local archive and install checks.")
    # Resolve only a caller-selected copy on a local drive. Reparse points
    # in an ancestor could otherwise redirect a local-looking path.
    validate = r"""    if (!$Archive) { throw 'Specify -Archive with the local Lite ZIP.' }
    if ($Archive -notmatch '^(?:[A-Za-z]:\\|\.\\)[^:]+$') { throw 'Use a drive path or a file in the current folder.' }
    $LocalZip = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Archive)
    if ($LocalZip -notmatch '^[A-Za-z]:\\' -or [IO.DriveInfo]::new([IO.Path]::GetPathRoot($LocalZip)).DriveType -ne 'Fixed') { throw 'Use a ZIP on a local fixed drive.' }
    $File = [IO.FileInfo]::new($LocalZip)
    $Parent = $File.Directory
    $Directories = [Collections.Generic.Stack[IO.DirectoryInfo]]::new()
    while ($Parent) {
        $Directories.Push($Parent)
        $Parent = $Parent.Parent
    }
    while ($Directories.Count) {
        $Parent = $Directories.Pop()
        if (!$Parent.Exists -or ($Parent.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Use a ZIP in a folder without links.' }
    }
    if (!$File.Exists -or ($File.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Use a local ZIP without links.' }
    [IO.File]::Copy($File.FullName, $Zip)
"""
    text = before + validate + after
    text = text.replace("Use install-windows.ps1 from a verified release.", "Use a verified local kit.")
    text = text.replace("during the download", "during installation")
    text = text.replace("This source template is pinned when the release archive is packaged.",
                        "Private build. Only a matching local ZIP can be installed.")
    body = text[text.index("$ErrorActionPreference ="):]
    install, condition, launch = body.partition("if ($Start) {\n")
    launch = launch.strip().removesuffix("}").strip()
    require(condition and launch.startswith("Start-Process ")
            and not re.search(r"https?:|WebRequest|\$Url|@RELEASE_TAG@|@ZIP_SHA256@", text, re.I),
            "Expected a local installer without a download step.")
    # The command is pasted while in the directory with the verified kit.
    lines = "$Archive = '.\\" + ZIP + "'\n" + install + launch
    return {INSTALLER: text.encode("ascii"), COMMAND: one_line(lines)}


def one_line(lines):
    commands = []
    for line in lines.splitlines():
        command = line.strip()
        if not command or command.startswith(("#", "if ($Expected -cnotmatch")):
            continue
        if commands and (commands[-1].endswith("{") or command.startswith("}")):
            commands[-1] += " " + command
        else:
            commands.append(command)
    return ("& { " + "; ".join(commands) + " }\n").encode("ascii")


def scripts(template, tag, checksum):
    if tag is None:
        return offline_scripts(template, checksum)
    require(re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+(?:-rc\.[0-9]+)?", tag)
            and re.fullmatch("[0-9a-f]{64}", checksum), "Expected a release tag and a SHA-256.")
    text = template.decode("ascii").replace("\r\n", "\n")
    require(text.count("@ZIP_SHA256@") == text.count("@RELEASE_TAG@") == 1,
            "Invalid installer placeholders.")
    text = text.replace("@ZIP_SHA256@", checksum).replace("@RELEASE_TAG@", tag)
    # Use the same literal commands for paste-in installation. No downloaded
    # script execution or policy changes are necessary. The ZIP is the only
    # network input and its digest is pinned in both variants.
    body = text[text.index("$ErrorActionPreference ="):]
    # Retain the download and launch commands verbatim, dropping only file
    # mode's optional local archive, placeholder check and switch handling.
    setup, _, rest = body.partition("    if ($Archive) {\n")
    _, _, rest = rest.partition("    } else {\n")
    download, _, rest = rest.partition("    }\n")
    install, _, launch = rest.partition("if ($Start) {\n")
    launch = launch.strip().removesuffix("}").strip()
    require(download.strip().startswith("Invoke-WebRequest ") and launch.startswith("Start-Process ")
            and "Get-FileHash" in install and "Expand-Archive" in install and "::Move(" in install,
            "Expected literal download, validation, install and launch commands.")
    return {INSTALLER: text.encode("ascii"), COMMAND: one_line(setup + download + install + launch)}


def run(*args):
    return subprocess.check_output(args, stderr=subprocess.DEVNULL, timeout=60)


def source_files(revision):
    names = [*ATTRIBUTION, TEMPLATE, GUIDE]
    entries = run("git", "ls-tree", "-lz", revision, "--", *names)
    result = {}
    for entry in entries.split(b"\0"):
        if not entry:
            continue
        head, name = entry.decode("ascii").split("\t", 1)
        mode, kind, _, size = head.split()
        require(name in names and name not in result and mode in ("100644", "100755")
                and kind == "blob" and 0 < int(size) <= 2 << 20, "Invalid source material.")
        data = run("git", "cat-file", "blob", revision + ":" + name)
        require(len(data) == int(size) and b"\0" not in data and data.decode("utf-8").strip(),
                "Invalid source text.")
        result[name] = data
    require(result.keys() == set(names), "Required release material missing.")
    return result


def package(options):
    require(not run("git", "rev-parse", "--show-prefix").strip()
            and not run("git", "status", "--porcelain"), "Use a clean source checkout.")
    revision = run("git", "rev-parse", "HEAD").decode("ascii").strip()
    require(re.fullmatch("[0-9a-f]{40}", revision), "Invalid source revision.")
    binary = regular(options.binary, 64 << 20)
    info = json.loads(run("go", "version", "-m", "-json", str(options.binary.resolve())))
    require(binary == regular(options.binary, 64 << 20), "Binary changed during inspection.")
    check_executable(binary, info, revision)

    source = source_files(revision)
    records = {name: source[name] for name in ATTRIBUTION}
    records["RUN.md"] = source[GUIDE]
    records["bluesoc.exe"] = binary
    records["SOURCE_REVISION"] = (revision + "\n").encode("ascii")
    files = {ZIP: archive(records)}
    files.update(scripts(source[TEMPLATE], options.tag, digest(files[ZIP])))
    files["SHA256SUMS"] = checksums(files)
    require(not os.path.lexists(options.out), "Choose a new output directory.")
    options.out.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=options.out.parent) as stage:
        release = Path(stage) / "payload"
        release.mkdir(mode=0o700)
        for name, data in files.items():
            output = release / name
            with output.open("xb") as f:
                f.write(data)
            require(regular(output, len(data)) == data, "Output read-back failed.")
        require(not os.path.lexists(options.out), "Output directory already exists.")
        release.rename(options.out)
    print(json.dumps({"target": "windows-amd64", "revision": revision,
                      "sha256": {name: digest(data) for name, data in files.items()}}))


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--binary", type=Path, required=True)
    p.add_argument("--out", type=Path, required=True)
    mode = p.add_mutually_exclusive_group(required=True)
    mode.add_argument("--tag", help="Build for a specific public download tag.")
    mode.add_argument("--offline", action="store_true",
                      help="Require a matching local ZIP. Generate no download URL.")
    try:
        package(p.parse_args())
    except ValueError as err:
        sys.exit(str(err) if type(err) is ValueError else "Unexpected metadata.")
    except (OSError, KeyError, TypeError, subprocess.SubprocessError, zipfile.BadZipFile):
        sys.exit("Windows packaging failed. Verify the clean source, tools and output directory.")
