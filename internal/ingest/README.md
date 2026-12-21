# Lite JSONL v1

Use one UTF-8 object per line. A complete row with its own host looks like this.

```json
{"id":"L-22","ts":"2026-03-10T12:00:00.001+03:00","host":"lab","kind":"login","result":"success"}
```

- Supply `Workspace` and `Source` to `Read`. A row cannot override them. Supply `host` on each row or as a default. Rows can override defaults for `host`, `product` and `user`.
- Include `ts` and `kind`. Times use RFC3339 with a mandatory zone and up to nine fractional digits. The event keeps the original timestamp and a UTC rendering. Optional `observed` defaults to the import clock. The locator records the physical line, counting from one.
- Optional strings `proc` and `parent` are process identities scoped to the source and host. Empty strings represent unknown optional identities. Remaining fields keep their JSON types, spelling and nesting in `attrs`. Decode stored JSON with `UseNumber` to retain large numeric attributes.
- Use an opaque string `id` that fits one URL segment. Envelope fields are limited to 512 bytes and may not contain control characters. Omitting `id` assigns `sha256-` followed by the lowercase hexadecimal SHA-256 of the row bytes. The digest excludes the terminating LF or CRLF and includes all other whitespace. Without IDs two identical rows represent one event, and changing the bytes creates a new event.
- A store must check the workspace, source and ID together. Return `accepted` on first insert, `duplicate` on identical retry or `conflict` on changed bytes, preserving the original. Abort the transaction if the reader or store fails.
- The parser counts malformed rows, empty lines, duplicate object keys, nesting past 32 levels and rows over 256 KiB as invalid. Counts cover every line. Details cover the first 100 invalid or conflicting lines.
