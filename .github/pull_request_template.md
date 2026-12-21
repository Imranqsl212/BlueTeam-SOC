## Outcome

Which user decision becomes easier? Describe the previous behavior, the smallest change and the result. Link a non-sensitive issue if one exists.

Follow SECURITY.md for confidential reports. Include only a minimal synthetic example and reviewed results. Never attach real logs, secrets, personal data, grants, databases, identifying screenshots or private paths.

## Verification

Give the exact command, platform, input, expected result and observed result for each relevant check. Include a failure before the fix and a negative control where applicable. Mark unavailable checks **NOT_RUN** and explain the impact.

Distinguish a cross-build from a native run, a synthetic fixture from an isolated integration and a provider catalog listing from actual generation.

## Boundaries and recovery

What changes in access, retention, cost, stored formats or network traffic? For a migration, describe the backup, restore and rollback checks. State which decisions remain with the operator.

## Review checklist

- [ ] I checked the diff for private data, generated output and unrelated changes.
- [ ] I added or updated focused tests where behavior changed and kept existing failure thresholds intact.
- [ ] I checked affected API contracts, instructions, accessible labels and both interface languages.
- [ ] I identified new dependencies or sample data, their provenance and any pending attribution review.
- [ ] My reproduction uses synthetic inputs without live host monitoring or a paid service.
