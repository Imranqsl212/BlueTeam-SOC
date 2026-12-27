"""Build and verify a fixed, data-only companion for the offline rules CLI.

Run from the candidate checkout using Python 3. No installed application is
started during packaging. End users need the matching CLI and the examples.
"""

import argparse
import json
import os
from pathlib import Path
import re
import sys
import tarfile
import zlib

ROOT = Path(__file__).resolve().parents[2]
sys.path[:0] = [str(ROOT / 'ops' / x) for x in ('service-input', 'distribution')]
from linux_kit import Invalid, archive, checksums, digest, require, unpack, write_kit
import portable


PRODUCT = 'blue-soc-rules'
EDITION = 'examples'
PREFIX = f'{PRODUCT}-{EDITION}'
SCHEMA = 'blue-soc-rules/1'
# Use only these reviewed examples. A worktree or additional suite in the
# same directory must never change the bytes distributed for a commit.
MATERIALS = {
    'LICENSE': 'LICENSE',
    'NOTICE': 'NOTICE',
    'README.md': 'docs/rules-ci.md',
    'README.ru.md': 'docs/rules-ci-ru.md',
    'MATRIX.md': 'internal/detect/MATRIX.md',
    'suites/checkout.yaml': 'tests/rules/checkout.yaml',
    'suites/third-export.yaml': 'tests/rules/third-export.yaml',
    'samples/events.jsonl': 'testdata/third-export/events.jsonl',
    'samples/rule-b.yml': 'testdata/third-export/rule-b.yml',
}
NAMES = [*sorted([*MATERIALS, 'SOURCE_REVISION']), 'SHA256SUMS']


def committed():
    def git(*args):
        return portable.git('-C', str(ROOT), *args)

    revision = git('rev-parse', '--verify', 'HEAD^{commit}').strip().decode('ascii')
    require(re.fullmatch('[0-9a-f]{40}|[0-9a-f]{64}', revision), 'Invalid source revision.')
    listing = git('ls-tree', '-lz', revision, '--', *MATERIALS.values())
    sizes = {}
    for entry in listing.rstrip(b'\0').split(b'\0'):
        meta, path = entry.decode('ascii').split('\t', 1)
        mode, kind, _, size = meta.split()
        require(mode == '100644' and kind == 'blob' and 0 < int(size) <= 512 << 10,
                'Expected a small committed text file.')
        sizes[path] = int(size)
    require(set(sizes) == set(MATERIALS.values()), 'Missing rules kit materials in HEAD.')
    files = {'SOURCE_REVISION': (revision + '\n').encode('ascii')}
    for name, path in MATERIALS.items():
        data = git('show', '--no-ext-diff', '--no-textconv', f'{revision}:{path}')
        require(len(data) == sizes[path] and b'\0' not in data and data.decode('utf-8').strip(),
                'Invalid committed text.')
        files[name] = data
    return files


def guide(data, ru):
    # Keep the commands and the two result tables in sync with the project
    # guides. Omit checkout-specific build, CI and benchmark instructions.
    source = data.decode('utf-8')
    title, _, summary, _ = source.split('\n\n', 3)
    opening, marker, rest = source.partition('```sh\n')
    commands, close, body = rest.partition('\n```')
    body, end, _ = body.partition('## Проверка самой команды' if ru else '## Verify the CLI itself')
    require(opening and marker and close and end and 'blue-soc-rules-result/1' in body,
            'Review the changed rules guide before packaging.')
    if ru:
        nav = '[English](README.md) · [Поддержка Sigma Lite](MATRIX.md)'
        intro = ('Проверьте SHA-256 обоих архивов по доверенным значениям перед распаковкой. '
                 'Это локальные примеры без программы. Нужна сборка Lite той же ревизии с командой '
                 '`rules test`. Из каталога `blue-soc-rules-examples` выполните проверку для своей ОС. '
                 'Остановитесь при первой ошибке.')
        installed = 'Для локальной установки Lite на Linux или macOS задайте путь к программе.'
        vps = 'Для установки одного сайта на VPS через `one-site.sh` задайте путь так.'
        run = ('Сравните `SOURCE_REVISION` с ревизией поставки. Выполните команды по отдельности. '
               'Не нужны исходники, компилятор, Node.js или запущенная панель.')
    else:
        nav = '[Русский](README.ru.md) · [Sigma Lite matrix](MATRIX.md)'
        intro = ('Check both archive hashes against trusted SHA-256 values before extraction. '
                 'These local examples contain no executable. Use the same revision of Lite with '
                 '`rules test` support. From `blue-soc-rules-examples` run the check for your OS. '
                 'Stop on any verification error.')
        installed = 'For Lite installed on Linux or macOS, select the installed CLI.'
        vps = 'For a VPS with one website installed using `one-site.sh`, select this CLI instead.'
        run = ('Match `SOURCE_REVISION` to the release revision. Run each command separately. '
               'No source checkout, compiler, Node.js or running console is required.')
    checks = ('```sh\ncase "$(uname -s)" in\n'
              '    Linux) sha256sum -c SHA256SUMS ;;\n'
              '    Darwin) shasum -a 256 -c SHA256SUMS ;;\n'
              '    *) false ;;\nesac\n```')
    lite = '```sh\ncli="$HOME/.blue-soc/app/bin/bluesoc"\n```'
    server = '```sh\nroot="$HOME/blue-soc-site"\ncli="$root/release-$(cat "$root/current")/bluesoc-lite"\n```'
    commands = commands.replace('bin/bluesoc ', '"$cli" ').replace('tests/rules', 'suites')
    body = body.replace('../tests/rules/', 'suites/').replace('bin/bluesoc ', '"$cli" ')
    label = 'предварительный экспорт v2' if ru else 'portable v2 preview'
    body = body.replace(f'[{label}](../internal/bundle/README.md)', label)
    text = '\n\n'.join([title, nav, summary, intro, checks, installed, lite, vps, server, run])
    text += '\n\n```sh\n' + commands + '\n```' + body.rstrip() + '\n'
    text = text.replace('testdata/third-export/', 'samples/')
    require('](../' not in text and 'bin/bluesoc rules' not in text and '"$cli" rules test' in text,
            'Expected a self-contained guide.')
    return text.encode('utf-8')


def materials():
    files = committed()
    for name in ('README.md', 'README.ru.md'):
        files[name] = guide(files[name], name.endswith('.ru.md'))
    files['MATRIX.md'] = files['MATRIX.md'].partition(b'\nRun `go test ')[0].rstrip() + b'\n'
    files['SHA256SUMS'] = checksums(files, NAMES)
    return {name: files[name] for name in NAMES}


def read_package(path, expected):
    require(path.name == PREFIX + '.tar.gz' and re.fullmatch('[0-9a-f]{64}', expected),
            'Supply the rules archive and a trusted SHA-256.')
    archive.directory(path.absolute().parent)
    data = archive.snapshot(path, 1 << 20)
    require(digest(data) == expected, 'Rules archive SHA-256 mismatch.')
    files = unpack(data, PREFIX, NAMES, ())
    require(re.fullmatch(b'(?:[a-f0-9]{40}|[a-f0-9]{64})\n', files['SOURCE_REVISION']),
            'Missing source revision.')
    for name in ('checkout', 'third-export'):
        data = files[f'suites/{name}.yaml']
        expected_header = f'schema: {SCHEMA}\nname: {name}\ndisclosure: reviewed\ncoverage: complete\n'
        require(data.startswith(expected_header.encode('ascii')), 'Expected the two reviewed example suites.')
    return EDITION, files


def metadata(files, checksum):
    return {'archive': PREFIX + '.tar.gz', 'sha256': checksum, 'members': len(files),
            'unsigned': True, 'suite_schema': SCHEMA, 'revision': files['SOURCE_REVISION'].decode().strip()}


def build(destination):
    original = archive.directory(destination)
    files = materials()
    require(os.path.samestat(original, archive.directory(destination)), 'Output directory changed.')
    result = write_kit(destination, PRODUCT, EDITION, files, read_package)
    return metadata(files, result['sha256'])


def main():
    args = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    commands = args.add_subparsers(dest='command', required=True)
    commands.add_parser('build').add_argument('destination', type=Path)
    verify = commands.add_parser('verify')
    verify.add_argument('archive', type=Path)
    verify.add_argument('sha256')
    options = args.parse_args()
    if options.command == 'build':
        result = build(options.destination.absolute())
    else:
        _, files = read_package(options.archive.absolute(), options.sha256)
        result = metadata(files, options.sha256)
    print(json.dumps(result, sort_keys=True))


if __name__ == '__main__':
    try:
        main()
    except (Invalid, portable.Invalid) as error:
        sys.exit(str(error))
    except FileExistsError:
        sys.exit('Archive or checksum already exists. Choose a fresh destination.')
    except (OSError, EOFError, ValueError, tarfile.TarError, zlib.error):
        sys.exit('Cannot read or write the rules kit. Check the checkout, archive and permissions.')
