# Version policy

Blue SOC uses semantic versions for source and application releases.

- Before `1.0.0`, a minor version may include a documented breaking API or storage change. Patch versions remain backwards compatible within the same minor version unless a security fix makes that impossible.
- At and after `1.0.0`, incompatible public API or documented file-format changes require a major version.
- Release candidates use `-rc.N`. Development snapshots are not releases and must not present themselves as newer stable versions.
- PostgreSQL schema, portable case bundle, endpoint spool, connector, OpenAPI, and provider protocol versions are explicit contracts. They do not inherit compatibility solely from the application version.
- A reader may support older input versions, but writers emit one documented current version. Unsupported versions fail explicitly.
- Saved investigations pin rule and model identifiers. Catalog refreshes never rewrite a saved selection silently.

Every release note lists storage migrations, API changes, supported platforms, rollback constraints, security changes, and known limitations. Compatibility claims require a passing gate record for the exact candidate.
