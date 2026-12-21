# Supported platforms

These labels apply to a single component and the operation described. See [run details by OS](PLATFORMS.md), the [machine-readable matrix](support-matrix.json) and [release gates](release-gates.json).

- **VERIFIED_LOCAL** means the named component ran locally with synthetic data on that platform.
- **PARTIAL** identifies a narrower exercise, translated execution or an earlier build.
- **BUILT_ONLY** covers compilation or packaging. **PLANNED** carries no verification credit and no delivery date.

| Component | macOS ARM64 | Linux ARM64 | Linux x86-64 | Windows x86-64 | Other |
| --- | --- | --- | --- | --- | --- |
| Web browser | VERIFIED_LOCAL / Chromium | PARTIAL / earlier Chromium | PLANNED / untested | PLANNED / untested | BUILT_ONLY / responsive bundle |
| Lite server | VERIFIED_LOCAL / SQLite | PARTIAL / isolated Debian | PARTIAL / translated Debian | BUILT_ONLY / PE with SQLite | PLANNED / untested |
| Team server | VERIFIED_LOCAL / one host, four local roles | PARTIAL / earlier PostgreSQL | PLANNED / untested | PLANNED / untested | PLANNED / untested |
| Blue SOC CLI | VERIFIED_LOCAL / local files | PARTIAL / server start only | BUILT_ONLY / separate CLI | BUILT_ONLY / PE | PLANNED / untested |
| Rust endpoint | BUILT_ONLY / no native collection | PARTIAL / isolated guest | PARTIAL / translated guest | PLANNED / separate Go companion | PLANNED / untested |
| Native package | PARTIAL / endpoint setup only | PARTIAL / endpoint setup | PARTIAL / translated setup | BUILT_ONLY / endpoint setup | PLANNED / untested |

[Endpoint setup](endpoint-install.md) is an unsigned command-line installer. On Apple Silicon the install, verification and removal exercise left both payloads stopped. Linux setup used disposable PID namespaces. The Windows companion uses Go. No Windows execution or signed desktop package is claimed. The [detailed build list](PLATFORMS.md) also covers Intel Macs and Windows ARM64.

See [Linux verification](linux.md), [known limitations](KNOWN_LIMITATIONS.md) and the [dated run record](STATUS.md).
