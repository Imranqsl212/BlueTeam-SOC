#!/bin/sh
# Usage: sh ops/linux/snapshot.sh SOURCE_DIRECTORY DESTINATION.tar|--paths
set -eu
export LC_ALL=C LC_CTYPE=C LANG=C COPYFILE_DISABLE=1
case "$2" in
  --paths) target=--paths ;;
  /*) target=$2 ;;
  *) target=$PWD/$2 ;;
esac
cd "$1"
set -- .github .gitattributes .gitignore .prettierrc CHANGELOG.md CODE_OF_CONDUCT.md CONTRIBUTING.md LICENSE \
	MAINTAINERS.md Makefile NOTICE README.md README.ru.md RUN.md SECURITY.md VERSIONING.md cmd docs go.mod go.sum *.go \
  endpoint internal ops package-lock.json package.json testdata tests third_party tsconfig.json web/index.html web/src
if [ "$target" = --paths ]; then
  printf '%s\0' "$@"
  exit
fi
tar --format=ustar --exclude='__pycache__' --exclude='*.pyc' --exclude='.DS_Store' \
  --exclude='.data' --exclude='.work' --exclude='*.db' \
  --exclude='*.token' --exclude='credentials' --exclude='access.json' \
  -cf "$target" "$@"
