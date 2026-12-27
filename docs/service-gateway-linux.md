# Check a temporary limit in a private Linux lab

The local **gateway-only kit** runs two synthetic HTTP applications, Nginx and a separate policy executor. It uses no panel, AI key, collector, Internet connection or external site. It exercises the data plane. The full panel, user roles, service registration and approval workflow have their own acceptance tests.

## Run the check

Choose the archive matching your Linux machine. Use `arm64` for AArch64 or `amd64` for x86-64. Use an ordinary account, a fresh private directory, a writable `/tmp` and a Linux system with loopback, Unix sockets, a POSIX shell, `tar`, `gzip`, `sha256sum` and standard command-line utilities. The kit includes the executables. A compiler, Go, Node.js and an installed Nginx are unnecessary.

Copy the archive and its separate checksum into that directory. The kit is unsigned. Verify its origin with the owner before use. The checksum detects changes to the supplied archive. Set `ARCH=amd64` instead on x86-64.

```sh
umask 077
ARCH=arm64
KIT=blue-soc-gateway-lab-linux-$ARCH
sha256sum -c "$KIT.tar.gz.sha256"
tar -xzf "$KIT.tar.gz"
cd "$KIT"
./bin/blue-gateway-lab check
```

Run each command only if the preceding one succeeded. Extraction starts nothing. The explicit check temporarily limits paired synthetic login reads on Shop only. Expect the following observations.

- In observation mode the repeated login is allowed and Nginx marks the dry-run decision.
- With enforcement enabled the second login returns HTTP 429. An order and the second site still return HTTP 200. The second site's policy version stays constant.
- Manual rollback and short local expiry return the login to observation. The checks use two- and four-second test leases. The normal default remains 600 seconds.
- A temporary HTTP 503 on an order check leaves the result unconfirmed. The executor rechecks after recovery without a panel.
- Repeated approval and restart preserve the original deadline. An independent edit stops automatic replacement. The previously loaded limit can remain active after the deadline during a conflict. The fixture owner explicitly resolves the synthetic edit.

The foreground check exits after verifying shutdown of its loopback listeners. Read progress on standard error and a short JSON result on standard output. A successful result reports `PASS` and eight checks. On failure, keep the diagnostic output in a private place and ask the lab operator to review it. Never point the exercise at a real service or modify an existing Nginx installation.

The kit adds no boot action, service or persistent policy. After a successful run, remove only the directory you created if you no longer need it. The adjacent `.check.json` is the packager's result for this exact checksum list. It makes no claim about production capacity or protection against a network flood.
