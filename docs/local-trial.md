# Try a local build on macOS or Linux

[Русский](local-trial.ru.md) · [Rule impact](rule-impact.md) · [Install a website](one-site-folder.md)

Start in a trusted local delivery folder containing `try.sh`, `SOURCE_REVISION`,
`SHA256SUMS`, `lite/` and `rules/`. This unsigned folder is separate from the
public RC2 download. Verify the checksum index against the digest supplied
separately. On macOS, use the following commands, stopping at the first error.

```sh
export LC_ALL=C LANG=C LC_CTYPE=C
shasum -a 256 SHA256SUMS
shasum -a 256 -c SHA256SUMS
```

On Linux replace `shasum -a 256` with `sha256sum`. Keep all files for the
whole-folder check. Use the [VPS instructions](one-site-folder.md) instead
when transferring only the two Linux server products.

In the full folder, open `START-HERE.html` in a browser. The guide and
`demo.mp4` work offline. Use a local player if your browser lacks H.264.
Read `VERIFICATION.md` for the tested revision and limits of the checks.

## Start the synthetic investigation

```sh
sh try.sh start
```

Open the printed loopback URL on this computer. Select the sample investigation
with eight events and open **Compare rules**. Follow [the steps for e06](rule-impact.md).
Keep this terminal open. The script starts only Lite in the foreground.
It enables no host collector, external notification service or traffic controls.

## Check the examples and stop

In another terminal in the same delivery folder run the following commands.
The tests work even when Lite is stopped. No Go, Node.js, model or network
connection is required.

```sh
sh try.sh test
sh try.sh stop
```

Expect two passing suites. To see an intentional failure, run `sh try.sh broken`
separately. It must exit 1 and name the missed `e06` and `ParentImage`.
For machine-readable output and exit codes, see [Offline tests](rules-ci.md).
A launch or extraction error cannot confirm a regression.

**Storage.** The first launch creates a private `.blue-soc-trial-` directory
with the complete source revision appended, directly under the account home.
Reopening this revision keeps the evidence. Each command verifies the local
archives it uses and removes its temporary program copy on normal exit.
The normal `.blue-soc` installation stays separate. Stop with the command
above or **Ctrl+C** in the original terminal. A stale socket after a forced
shutdown requires checking the original process before attempting recovery.
Keep the trial private and use synthetic data only.

The launcher creates a private `TRIAL_REVISION` file only when it creates
the trial directory. Start and stop require that marker to match the build.
If the folder already exists with a missing or different marker, leave it
intact. Use its original launcher or a separate account for this trial.
Do not copy the marker into another profile.

## Repeat the checks as a maintainer

Use a clean Git checkout on macOS or Linux. Set `KITS` to a reviewed directory
containing just the 47 distribution files under `lite/`, `rules/`, `inbox/`,
`agents/` and `linux-kits/`. Set `KIT_SHA256` from your build record. It is the
SHA-256 of the sorted list of those 47 hashes, one lowercase digest, two spaces,
the relative POSIX path without `./` and a newline per file. Sort by path in
ASCII order. Keep this record separate from the input files.

Choose a new absolute `FOLDER` outside the kits. Use physical paths with
existing parents. The assembler adds the exact launcher and full revision
from HEAD. Include other reviewed files explicitly, one `--include NAME FILE`
per item. Use simple ASCII names with letters, digits, underscores, hyphens
or dots. The directory containing the delivery can have spaces.

```sh
python3 -I -B ops/rules-kit/assemble_delivery.py "$KITS" "$KIT_SHA256" "$FOLDER" --json
```

Expect 49 indexed files before attachments. Record `manifest_sha256` outside
the new folder. After transfer use that value as `MANIFEST_SHA256` and set
`REVISION` to the intended 40-character Git SHA. The check rejects missing
or unlisted entries (including hidden files), links, inconsistent kit indexes,
sidecars or Lite and example revision stamps. It verifies all file hashes.
The folder remains unsigned. Verify the origin of the kits separately.

```sh
python3 -I -B ops/rules-kit/verify_delivery.py "$FOLDER" "$MANIFEST_SHA256" --revision "$REVISION"
BLUE_SOC_TRIAL="$FOLDER" BLUE_SOC_TRIAL_SHA256="$MANIFEST_SHA256" python3 -I -B tests/ruleskit/test_delivery.py -v
BLUE_SOC_TRIAL="$FOLDER" python3 -I -B tests/ruleskit/test_trial.py -v
```

The test launches two supervised sessions in a fresh temporary home, checks
the original trial database and an untouched stand-in for a previous Lite
installation, and verifies both successful and intentionally failing suites.

### Include the offline guide and review material

For the complete 59-file delivery plus its checksum list, use this alternative
to the minimal assembly command. Install the project's Node.js dependencies
in a clean Git checkout and run `make candidate-sbom` for the archive and
source inventory. Set `FOLDER` and `GUIDES` to new directories outside the
checkout. Set `REVIEW` to the directory with both reviewed reports and the
screen recording of this build. Use absolute directory paths. Keep all
inputs on one revision. Repeat the folder checks above with the new
`manifest_sha256` returned by this command.

```sh
node ops/rules-kit/offline-guide.mjs "$GUIDES" &&
python3 -I -B ops/rules-kit/assemble_delivery.py "$KITS" "$KIT_SHA256" "$FOLDER" \
  --include START-HERE.html "$GUIDES/START-HERE.html" \
  --include START-HERE.ru.html "$GUIDES/START-HERE.ru.html" \
  --include VERIFICATION.md "$REVIEW/VERIFICATION.md" \
  --include VERIFICATION.ru.md "$REVIEW/VERIFICATION.ru.md" \
  --include demo.mp4 "$REVIEW/demo.mp4" \
  --include LICENSE "$PWD/LICENSE" --include NOTICE "$PWD/NOTICE" \
  --include sbom.spdx.json "$PWD/.work/evidence/sbom.spdx.json" \
  --include release/blue-soc-source.tar.gz "$PWD/release/blue-soc-source.tar.gz" \
  --include release/blue-soc-source.tar.gz.sha256 "$PWD/release/blue-soc-source.tar.gz.sha256" --json
```

Each script-free page contains eight chapters. References outside those
chapters appear as paths in the source archive or plain text. The SPDX
inventory describes source and dependencies. It cannot establish binary
provenance or release approval.
