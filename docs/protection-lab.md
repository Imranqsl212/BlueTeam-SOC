# Try a real protection decision on two local sites

[Русский](protection-lab.ru.md)

This private exercise starts a disposable Blue SOC panel, two local applications, Nginx, a separate gateway controller, a local receipt service and an isolated Linux guest. No AI key is needed. The exercise uses synthetic identities and records. The Linux collector runs **only inside the networkless guest**. This exercise never attaches to an existing site.

## Start from the local Apple Silicon kit

Use an ordinary account in a private directory on your Mac. Verify the archive against the separate SHA-256 record before extracting it into an empty folder. The kit is unsigned. A checksum detects damage but cannot identify the supplier. The local RC3 kit has no public download.

You need Node.js 22 or newer, a browser and a running local Docker engine with the ARM64 `debian:bookworm-slim` image already cached. The check accepts a local Unix socket with the `desktop-linux` or `default` context. It never pulls an image. Team also needs local `initdb`, `postgres` and `pg_isready` programs from the same PostgreSQL installation. No existing PostgreSQL server is needed.

Open the extracted `blue-soc-protection-lab-darwin-arm64` directory. Quote
its full path if it contains spaces. Keep this directory writable by your
account and more than 512 MiB free on `/tmp`. On macOS the wrapper selects
`desktop-linux`. If your approved local engine uses `default`, prefix each
check and start command with `BLUE_DOCKER_CONTEXT=default`. Keep your
global Docker settings unchanged.

Check the prerequisites and start the foreground supervisor. The check
inspects the local tools, image and available space. It leaves the ports
unbound and the services stopped. The Team check also compares PostgreSQL
major versions.

```sh
./bin/blue-lab check
./bin/blue-lab start
```

Open only the loopback address it prints. Keep the terminal open. In another terminal, from the same directory, run the following command when you are done.

```sh
./bin/blue-lab stop
```

Look for `Protection lab stopped. Private databases, credentials and guest removed.`
If you see `No protection lab socket in this checkout.`, confirm that the
second terminal is in the same directory. This reply alone cannot confirm
shutdown, even when the command exits successfully.

Ctrl+C in the first terminal also requests shutdown. The exercise stops after 55 minutes. Wait for confirmation. Stopping removes its databases, local policies, Linux guest, credentials and logs. Closing the browser alone leaves processing active. The interactive supervisor stops the entire lab if a child exits. The independent expiry test below deliberately stops just the panel while the local executor continues running. If shutdown cannot be confirmed, keep the private directory until the operator has checked its own processes. Avoid terminating unrelated Docker or database services.

## Follow a request and review a decision

1. In **Services** choose **Add Infrastructure**, **Website · Nginx** and **Configured live reader**. Select `shop · production · nginx · lab`. In the Russian interface the same entry ends with `стенд`. Choose **Review connection**, name the service and include the application and Linux guest. Review your permission, then **Connect sources** and **Send test request**. A domain alone provides no logs.
2. Open **Service overview**. One order should be counted once. Select the populated chart interval, open an order record and **Follow request**. Check that its two observations have the same request ID. Choose **Website · Nginx** again and connect `second` with its application. Send its test request. Return to `shop` in the **Service** list.
3. Under **Notifications** enable **Send incident updates** for the local duty receiver. Choose **Preview route**, review the matching rules and queue, then **Save route** and **Send test notification**. Check the receipt. Channel acceptance and a human acknowledgement have different meanings.
4. Under **Infrastructure** expand **Test the workflow**. Choose **Load normal activity**, then **Load sign-in refusals**. The exercise accepts 40 records and 20 records respectively. These synthetic file records do not send sign-in traffic. Choose **Open incident** and review the six application-confirmed refusals. They establish a change in outcomes. They do not identify the cause.
5. Choose **Review protection** and **Check in observation mode**. This makes four small, ordinary GET requests. The forecast estimates possible impact while Nginx continues admitting requests. When the preview is available, review the service, `/api/login`, expiry and rollback. Choose **Propose limit** and confirm the proposal. A proposal alone changes no traffic.
6. In Lite, explicitly **Approve and apply** the reviewed proposal. For each decision, check the values in the dialog, select the confirmation box and choose **Confirm decision**. Wait for **Limit verified**. Check the repeated login read for HTTP 429, and the order and second site for HTTP 200. Compare equal observed intervals. If the panel lacks evidence, leave the result unconfirmed. Lost visibility never proves improvement.
7. Choose **Roll back limit**, confirm and wait for **Observation restored**. The second login should pass again with a dry-run decision. To test automatic expiry separately, repeat the first six steps with a fresh lab. Leave the process running for the full ten minutes without a manual rollback. If another operator changed the configuration, record the conflict and compare the newer version **before stopping**. The executor leaves the changed file alone and cannot guarantee removal of the earlier limit. A normal lab shutdown removes the temporary directory, including that file.

## Repeat with a team

Start a fresh session with `./bin/blue-lab check-team` and `./bin/blue-lab team`. Use the private role files identified in the terminal only on this loopback unlock screen. Keep their contents out of chat, URLs, command lines and recordings.

An **admin** sets up the sources and receiver and runs the observation check. An **analyst** proposes from the case. A separate **approver** reviews the exact pending version, confirms it and can roll it back. A **viewer** can inspect evidence. Use separate browser contexts, or sign out before changing roles. The separate `other` administrator belongs to a different workspace. The exercise uses a temporary PostgreSQL cluster with TCP disabled, plus a private SQLite database.

## From a source checkout

Use the normal project prerequisites, a trusted Rust toolchain with the matching Linux musl target, Python 3 and local development caches. Run `make protection-lab`, or `make protection-lab TEAM=1` for role separation. Run `make protection-lab-stop` in the same checkout. The source build can retrieve the pinned public Nginx source if it has no cached copy. For offline use supply `BLUE_NGINX_SOURCE` pointing to the verified archive. The prebuilt kit requires no compiler.

`make verify-protection` exercises the browser and real gateway with a 35-second test lease. `make verify-protection-full` repeats it with the normal 600 seconds. These commands also require a supported local Chromium browser and the Team prerequisites. The independent Linux node installation is checked separately with `make verify-protection-node`. This lab grants no authority over an operator's actual Nginx configuration, firewall or cloud account.

## Record the handoff locally

From the source checkout, install the test dependencies and prepare the
same Team lab prerequisites. Use a Chromium browser, FFmpeg with libx264,
and ffprobe on the command path. Keep at least 1 GiB free. Run the following
on its own, outside any performance sample.

```sh
make protection-film TOUR_LANG=en
```

The command prints a new private folder under `.work`. Open `tour.en.html`
or `tour.ru.html` locally. Both pages use the same MP4 and seven unmodified
PNG captures. The captions below the video viewport follow `TOUR_LANG`
(`en` or `ru`). Open the transcript to read all 20 steps in either
language. Use the frame links to open the original images. The comparison
shows the first pair of equal Nginx intervals recorded after approval.
A later sample at manual rollback appears separately in `result.json`.
HTTP status alone cannot establish a completed purchase or sign-in.

Keep the files together. Both WebVTT tracks are separate. If your browser
does not decode H.264 locally, open the MP4 in a compatible player.
The recorder reopens both pages offline and checks the images, keyboard
navigation, six viewport widths and print layout. `result.json` records
these checks, the source revision, local changes, binary digests and hashes
of the video and images.

The recording starts only inside the disposable application after sign-in.
It uses a fresh Team lab, a synthetic incident and a real Nginx. It pauses
for the peer setup, the offline notification exercise and role changes.
No user desktop or microphone is recorded. The test closes the lab and
removes intermediate video frames. Keep the local result private.
The clip shows manual rollback. Use `make verify-protection-full` to
independently check automatic expiry with the panel stopped.
