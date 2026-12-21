# Maintainer guide

The GitHub repository belongs to [Imranqsl212](https://github.com/Imranqsl212). The owner must confirm the initial maintainer list and a monitored private channel before publishing the source. See [how to report a security concern](SECURITY.md#reporting-a-concern).

## Responsibilities

- Preserve user data and backwards-compatible recovery paths.
- Require evidence for security, platform, connector, provider and performance claims.
- Review generated code, dependencies, licenses, synthetic fixtures and release contents.
- Require explicit approval for external actions, deployments, publications and billable tests.
- Coordinate changes to shared schemas, navigation, lockfiles, build scripts and release metadata.
- Record conflicts of interest and obtain independent review for critical release criteria and security fixes.

## Change review

At least one maintainer reviews ordinary changes. A second independent reviewer reproduces critical/high-impact security fixes, migrations, backup/restore changes, workspace authorization, provider egress policy, and release candidate gates. The author of a critical gate cannot be its only verifier.

## Release

Use [the release checklist](docs/release.md), exact candidate archive, [gate register](docs/release-gates.json), [platform matrix](docs/supported-platforms.md), dependency/license review, and private owner publication checklist. Keep the prior known-good candidate locally. Tags, packages, images, public releases, announcements, and visibility changes are owner actions.
