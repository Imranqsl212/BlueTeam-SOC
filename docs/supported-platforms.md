# Supported platforms

The labels below apply to one component at a time. [Checks by OS](PLATFORMS.md) distinguish native runs, containers, translation and builds. The table retains the public RC2 baseline. Private RC3 service checks are listed separately for each observed target. They do not raise a published support level. See also the [machine-readable results](support-matrix.json), [dated evidence](STATUS.md) and [open release gates](release-gates.json).

- **VERIFIED_LOCAL** means the stated scope ran in the local lab on synthetic data.
- **PARTIAL** covers narrower operations, including hosted runners and Linux guests. Consult each record for its limits.
- **BUILT_ONLY** credits compilation or packaging. **PLANNED** has no execution credit or delivery date.

| Component | macOS ARM64 | macOS Intel | Linux ARM64 | Linux x86-64 | Windows x86-64 | Windows ARM64 | Other |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Web demo | VERIFIED_LOCAL / 3 engines | PARTIAL / 3 engines | PARTIAL / 3 engines | PARTIAL / 3 engines | PARTIAL / 3 engines | PARTIAL / Chromium | PLANNED / unverified |
| Web browser | VERIFIED_LOCAL / 3 engines | PARTIAL / 3 engines | PARTIAL / 3 engines | PARTIAL / 3 engines | PARTIAL / 3 engines | PARTIAL / Chromium | BUILT_ONLY / responsive bundle |
| Lite server | VERIFIED_LOCAL / SQLite | PARTIAL / hosted install | PARTIAL / Ubuntu and guests | PARTIAL / Ubuntu and guest | PARTIAL / PowerShell | PARTIAL / source build | PLANNED / unverified |
| Team server | VERIFIED_LOCAL / four roles | PLANNED / unverified | PARTIAL / two devices | PARTIAL / two devices | PLANNED / unverified | PLANNED / unverified | PLANNED / unverified |
| Blue SOC CLI | VERIFIED_LOCAL / local files | PARTIAL / Lite commands | PARTIAL / Lite commands | PARTIAL / Lite and analytics | PARTIAL / Lite commands | PARTIAL / start | PLANNED / unverified |
| Fleet receiver | PARTIAL / paired lab | PARTIAL / loopback | PARTIAL / paired lab | PARTIAL / paired lab | PARTIAL / enrolled | PARTIAL / loopback | PLANNED / unverified |
| Endpoint agent | BUILT_ONLY / setup only | BUILT_ONLY / setup only | PARTIAL / private guests | PARTIAL / private guests | PARTIAL / enrollment | PARTIAL / enrollment | PLANNED / unverified |
| Rust endpoint | BUILT_ONLY / setup only | BUILT_ONLY / setup only | PARTIAL / private guests | PARTIAL / private guests | PLANNED / unverified | PLANNED / unverified | PLANNED / unverified |
| Native package | PARTIAL / endpoint setup | PARTIAL / endpoint setup | PARTIAL / endpoint setup | PARTIAL / endpoint setup | PARTIAL / endpoint setup | PARTIAL / endpoint setup | PLANNED / unverified |

The [web demo](demo/index.html) is a static page. **Web browser** covers the installed console. The **Native package** row covers the unsigned [endpoint installer](endpoint-install.md). Only the [five Lite packages](lite-preview.md) are available to download. Windows uses a Go companion in place of the Rust collector. Process sampling ran only on Linux guests.

Source checks and hosted runs have narrower scope than independent deployment. See [Linux](linux.md), [first connection](fleet-quickstart.md) and [known limitations](KNOWN_LIMITATIONS.md).
