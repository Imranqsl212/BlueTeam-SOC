"""Single-use matcher. The only output is a fixed exit status."""

import re
import resource
import sys


def limit(kind, cap):
    _, hard = resource.getrlimit(kind)
    if hard != resource.RLIM_INFINITY:
        cap = min(cap, hard)
    resource.setrlimit(kind, (cap, cap))


def worker():
    limit(resource.RLIMIT_CORE, 0)
    limit(resource.RLIMIT_FSIZE, 0)
    limit(resource.RLIMIT_CPU, 2)
    limit(resource.RLIMIT_NOFILE, 24)
    limit(resource.RLIMIT_NPROC, 1)
    if sys.platform.startswith("linux"):
        limit(resource.RLIMIT_DATA, 128 * 1024 * 1024)
        limit(resource.RLIMIT_AS, 256 * 1024 * 1024)

    size = int.from_bytes(sys.stdin.buffer.read(4), "big")
    if not 1 <= size <= 8192:
        return 11
    rule = sys.stdin.buffer.read(size)
    data = sys.stdin.buffer.read(512 * 1024 + 1)
    if len(rule) != size or not 1 <= len(data) <= 512 * 1024:
        return 11

    # Accept a closed grammar: one identifier, one printable ASCII literal,
    # optional nocase, one reference. No imports, includes, modules, external
    # variables, expressions, regexes, escapes, or additional declarations.
    syntax = (
        rb"\s*rule\s+[A-Za-z_][A-Za-z0-9_]{0,62}\s*\{\s*strings\s*:\s*"
        rb"(\$[A-Za-z_][A-Za-z0-9_]{0,62})\s*=\s*"
        rb'"[\x20-\x21\x23-\x5b\x5d-\x7e]{6,128}"(?:\s+nocase)?'
        rb"\s+condition\s*:\s*\1\s*\}\s*"
    )
    if not re.fullmatch(syntax, rule):
        return 11
    try:
        import yara
    except ImportError:
        return 12
    if yara.__version__ != "4.5.4":
        return 12
    try:
        rules = yara.compile(source=rule.decode("ascii"), includes=False, error_on_warning=True)
        found = rules.match(data=data, timeout=1, fast=True)
    except yara.SyntaxError:
        return 11
    return 0 if found else 10


if __name__ == "__main__":
    try:
        status = worker()
    except Exception:
        status = 13
    sys.exit(status)
