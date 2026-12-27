# Unpack one website from a local delivery folder

[Русский](one-site-folder.ru.md) · [Install and review](one-site.md)

On Ubuntu 24.04 x64, sign in as the ordinary account that will run the
[one-site installation](one-site.md). Start in the folder containing
`SHA256SUMS`, `SOURCE_REVISION`, `linux-kits/` and `inbox/`. Keep the original
root manifest even if you copied only the x64 VPS archive, its adjacent
`.sha256`, the nine Inbox files and the revision. Other products can stay
on the transfer machine.

Replace `MANIFEST_SHA256` with the **64-character SHA-256 of the root
SHA256SUMS** obtained separately from the person who supplied the folder.
Stop if you cannot verify that value. Use GNU tar, gzip and coreutils.

For a **first install**, use the two directory assignments below as written.

**Updating an existing site?** Start in the **new** delivery folder with
its own trusted manifest digest. In addition to replacing `MANIFEST_SHA256`,
set `console="$HOME/verified-console-next"` and `inbox="$HOME/verified-inbox-next"`
in the block. Keep the trailing `&&`. Choose fresh names on every update
and carry those names through the upgrade steps. Keep the previous kits.

```sh
umask 077 &&
kit=blue-soc-vps-linux-amd64.tar.gz &&
console="$HOME/verified-console" &&
inbox="$HOME/verified-inbox" &&
printf '%s  SHA256SUMS\n' MANIFEST_SHA256 | sha256sum -c - &&
(
  for dir in "$console" "$inbox"; do
    if [ -e "$dir" ] || [ -L "$dir" ]; then
      printf 'STOP %s\n' "$dir" >&2
      exit 1
    fi
  done
  for file in SOURCE_REVISION "linux-kits/$kit" "linux-kits/$kit.sha256" inbox/*; do
    [ -f "$file" ] && [ ! -L "$file" ] &&
      row=$(sha256sum "$file") && grep -Fqx "$row" SHA256SUMS ||
      { printf 'STOP %s\n' "$file" >&2; exit 1; }
  done
) &&
cat SOURCE_REVISION &&
(cd ./linux-kits && sha256sum -c "$kit.sha256") &&
(cd ./inbox && sha256sum -c SHA256SUMS) &&
mkdir -m 700 "$console" "$inbox" &&
tar -xzf "linux-kits/$kit" --strip-components=1 -C "$console" &&
cp inbox/* "$inbox/" &&
(cd "$inbox" && sha256sum -c SHA256SUMS) &&
cd "$console" &&
sha256sum -c SHA256SUMS
```

On any error, stop. Keep existing directories and any partial extraction.
For a checksum failure, obtain a matching copy and verify its manifest
again. After success the shell is in the newly extracted console directory.

- For a **new installation with `one-site.sh`**, follow [Install and review](one-site.md)
  from the first command block. It sets up Blue Inbox too. Skip the
  standalone receiver installer. Both services wait for approval.
- For an **existing managed installation**, skip `install`. Return to the previous
  verified console directory for [pause and backup](one-site.md#pause-recover-and-remove),
  then use the two new directories for the upgrade.
- For a **manual installation**, including earlier RC3 kits without `one-site.sh`,
  keep the original profile. Follow [the manual update steps](one-site.md#existing-manual-profiles)
  even if the new kit contains a launcher.
