# Linux arm64 verification

Use this optional runner from the checkout root on a native ARM64 Docker host. It checks a separate copy of the current sources. The regular Lite build and runtime do not require Docker.

```sh
# Docker Desktop on Apple Silicon
sh ops/linux/verify.sh desktop-linux

# Local native arm64 Docker Engine
sh ops/linux/verify.sh default

# Also exercise the original v1 release and upgrade a real Team pair.
sh ops/linux/verify.sh desktop-linux "$V1_RELEASE_DIR"
```

The runner accepts only the two named Docker contexts and requires a Unix socket. It expects a running local engine, a POSIX shell, tar and curl. Linux tools run inside a disposable Ubuntu 24.04 container. The local host gets no system packages. The runner limits the container to two CPUs, 2,200 MiB of memory with no extra swap, and 384 processes. It publishes no ports and mounts no host directories. An exit trap stops the container. A 30-minute lifetime also bounds abandoned runs.

## Preparation and isolation

- The preparation phase needs Internet access for the pinned Ubuntu image, GCC, Git, supporting packages, PostgreSQL 16, Go and npm dependencies, two Python wheels and Playwright's ARM64 Chromium Headless Shell. The image digest is in [verify.sh](../ops/linux/verify.sh). Go 1.26.4 and Node.js 24.16.0 archives are cached under `.work/linux`. The container checks their pinned SHA-256 values before extraction. Ubuntu package updates remain variable.
- The offline rules and SBOM tests create disposable Git repositories inside the guest. The rules test commits the nine example inputs, changes a working file and checks that packaging still reads the committed bytes. The host repository history stays on the host. Running the installed console, Inbox and agent does not require Git.
- The dependency phase uses the Makefile, module files, npm manifests and Python requirements. It runs `make bootstrap` with a fresh module and npm cache under the container's unprivileged user. The host's package caches, Git settings and credentials are excluded.
- Docker disconnects the bridge before loading the project source archive. The runner checks for zero connected networks, mounts and published ports, then verifies that only loopback addresses are assigned. The source copy excludes local databases, build outputs, caches, downloaded toolchains, internal execution prompts and existing browser profiles. The acceptance oracle pins the reviewed public fixture digests and runs without internal planning files.
- The offline phase runs `make verify` and `sha256sum --check release/*.sha256`. This includes the Go and client tests, native packaging, both optional Python test suites, a smoke test of the extracted package and the browser journey. The final package and checksum stay under the printed `.work/linux/run.*/release` directory. They are unsigned local outputs.
- When the checkout contains the Team package, the offline phase also starts a fresh local PostgreSQL cluster in a private temporary directory. It uses peer authentication over a Unix socket, disables TCP listeners and supplies the test connection only inside the container. The runner checks the driver's license against the downloaded module, exercises paired backup and restore, and reruns the root, Team storage, app, model client and HTTP tests with Go's race detector and `-count=1`. It stops this temporary cluster on exit.
- The [lifecycle test](../tests/teamdemo/README.md) checks repeated starts, refusal of a duplicate launcher and persistence of revocation across restarts.
- A separate cluster runs through `make team` as UID 1000 with a newly generated private demo directory. It uses local trust authentication inside that private socket directory and no TCP listener. The browser test uses four separate Chromium contexts and two concurrent edits at the same case version. It expects one commit and one HTTP 409. **Refresh case** must load the committed version, keep the draft, and reset unsubmitted owner and disposition changes. A full reload and sign-in must show matching decision history. The test checks viewer and approver restrictions and blocks requests away from the assigned loopback origin. `make team-stop` ends the app and its private database. Credentials, test databases and browser profiles stay inside the disposable container.
- On the same disposable application, the administration browser test revokes and restores one viewer grant and previews retention without applying it.
- If supplied, `V1_RELEASE_DIR` must point to the [two original v1 archives](team-recovery.md#reproduce-the-linux-migration-drill). An additional socket-only cluster runs the migration drill with separate roles. The verifier checks the pinned archive digests before extracting the previous executable and backup scripts. Only synthetic decisions and grants are used. The drill confirms a one-record retention plan on an artificially aged history entry in this cluster.

The Linux runner does not fetch models or enable inference. Live model checks require a separate opt-in environment. The Linux tests use a local HTTP stand-in for those code paths.

## Environment checked

The initial Lite source snapshot ran under Docker Desktop 29.9.3 on Apple Silicon with Ubuntu 24.04.5 LTS, Linux 7.0.14-linuxkit aarch64, GCC 13.3.0 with CGO, Go 1.26.4, Node 24.16.0, npm 11.13.0 and Python 3.12.3. Python packages were `evtx==0.18.0` and `yara-python==4.5.4`. This ARM64 check is separate from the [hosted workflow](../.github/workflows/verify.yml), which selects Python 3.11.

The initial offline `make verify` passed on 2026-12-18. It covered 17 Go packages with tests, 24 Node tests, 4 EVTX tests and 5 YARA tests. The extracted archive served the embedded client with 8 synthetic events and 3 alerts. Chromium Headless Shell 149.0.7827.0 completed the browser journey, including landing checks at 390, 768, 1024 and 1440 pixels.

The Team v1 check used a fresh source copy in the same disconnected container, reusing its installed dependencies and build cache. The stages above ran separately. An initial archive filter omitted the synthetic `internal/readers/testdata/auth.log` fixture. After correcting that filter, `make verify` passed with 20 Go packages containing tests, 24 client tests, 2 recovery tests, 4 EVTX and 5 YARA tests. The race detector run passed 47 top-level tests across four packages with PostgreSQL 16.16. `TestLiveOllama` and the live evaluation were skipped in Linux. After the browser test switched to role-based selectors for populated fields, the Team journey passed against the same binary, including conflict handling and clean shutdown.

Both executables and the PostgreSQL driver license matched their archived copies byte for byte. The host and container verified SHA-256 `23c7fac091e4555989dd047005cc3e7d57b1292b3e1ab089fcf3f76f866f8486` for that unsigned Linux ARM64 archive. New archives may have different checksums because packaging retains file timestamps.

## Team v2 verification

A fresh source copy ran in another disconnected Ubuntu 24.04.5 ARM64 container with PostgreSQL 16.16. The verification reused that container's installed dependencies and build cache. `make verify` passed with 20 Go packages containing tests, 24 client tests, 3 recovery tests, 4 EVTX tests and 5 YARA tests. The extracted package served all 8 synthetic events and 3 alerts. The live Ollama test and evaluation were skipped.

The race detector passed 68 top-level tests across five packages. A follow-up check ran the updated migration test file through formatting, vet, ordinary tests and the race detector against another new cluster. It added three passing top-level tests for partial v1 and v2 schemas and sequence continuity. The executables stayed unchanged.

Lite, Team and administration browser journeys passed in Chromium Headless Shell 149.0.7827.0. The viewer received HTTP 403 after revocation and HTTP 200 after reinstatement. The grant log showed the administrator and both reasons. The empty retention preview removed nothing. The lifecycle test also passed with three private starts.

The [migration drill](team-recovery.md#reproduce-the-linux-migration-drill) reproduced five original Team tables, preserved the viewer revocation through migration, then verified all seven tables and the next grant audit ID after a second recovery. The host and container verified SHA-256 `a320f8ba0bffa17c6c433c43a6e3f9fa3f4d47d0f797ee100b52c4f28b07e73b` for the unsigned Linux ARM64 archive. Both executables and the PostgreSQL driver license matched their archived copies byte for byte.
