#!/bin/sh
# Runs only in the throwaway Ubuntu 24.04 arm64 container created by verify.sh.
set -eu
test -f /.dockerenv && test "$(uname -m)" = aarch64 || exit 2
cd /tmp
chmod 0644 dependencies.tar
echo 'ef758ae7c6cf9267c9c0ef080b8965f453d89ab2d25d9eb22de4405925238768  go1.26.4.linux-arm64.tar.gz
524659219d6a207a7400f2bde15d19ba060ffbe0d32a8643319ad67e3bb64c78  node-v24.16.0-linux-arm64.tar.xz' | sha256sum --check
export DEBIAN_FRONTEND=noninteractive
apt-get -o Acquire::Retries=1 -o Acquire::Languages=none -o Acquire::http::Timeout=30 update
apt-get install -y --no-install-recommends gcc git libc6-dev make ca-certificates xz-utils python3-venv \
  fonts-liberation libasound2t64 libatk-bridge2.0-0t64 libatk1.0-0t64 libatspi2.0-0t64 \
  libcairo2 libcups2t64 libdbus-1-3 libdrm2 libgbm1 libglib2.0-0t64 libnspr4 libnss3 \
  libpango-1.0-0 libx11-6 libxcb1 libxcomposite1 libxdamage1 libxext6 libxfixes3 \
  libxkbcommon0 libxrandr2 postgresql-common
echo 'create_main_cluster = false' >> /etc/postgresql-common/createcluster.conf
apt-get install -y --no-install-recommends postgresql-16
tar -xzf go1.26.4.linux-arm64.tar.gz -C /opt
tar -xJf node-v24.16.0-linux-arm64.tar.xz -C /opt
install -d -o 1000 -g 1000 /work /home/ubuntu
