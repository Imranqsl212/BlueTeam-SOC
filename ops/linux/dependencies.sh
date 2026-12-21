#!/bin/sh
set -eu
cd /work
export PATH="/opt/go/bin:/opt/node-v24.16.0-linux-arm64/bin:$PATH"
export GOMAXPROCS=2 GOTOOLCHAIN=local
tar -xf /tmp/dependencies.tar
go telemetry off
go version
node --version
npm --version
python3 --version
make bootstrap
python3 -m venv .work/forensics
.work/forensics/bin/python -m pip install --only-binary=:all: -r ops/requirements.txt
node_modules/.bin/playwright-core install --only-shell chromium
