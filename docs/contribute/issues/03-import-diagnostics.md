# Identify the invalid field in an SSH login export

**Labels** · `good first issue`

When a login line has the expected structure, an invalid peer address and an out-of-range port produce the same error. A field name would help someone repair a file without disclosing any values.

## Where to start

Find `auth` in `internal/readers/readers.go`. Add tests in `internal/readers/diagnostic_test.go` using an in-memory copy of the two synthetic lines in `internal/readers/testdata/auth.log`. Change one value on the second line at a time and call `Convert("auth", data)`. No SSH service is needed.

## Done when

- [ ] Port `0` or `65536` produces a port-specific hint. Peer `192.0.2.999` produces an address-specific hint.
- [ ] Each error identifies `auth line 2` and returns no converted rows. Assert that the message contains only the format, line number and static hint.
- [ ] The existing IPv6 address works with ports `1` and `65535`. Unrecognized lines retain their general format error.
- [ ] The accepted grammar, event IDs and checked-in example remain unchanged.

## Check

From the repository root with Go modules cached, run

```sh
GOPROXY=off go test -count=1 ./internal/readers
```
