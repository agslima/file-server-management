# Deployment profiles and env contract

This documentation defines explicit environment profiles:

- `dev`: local developer workflows and kind smoke
- `test`: explicitly selected test environments (scanner simulation only when requested)
- `stage`: prod-like wiring with non-production credentials
- `prod`: strict profile requiring secret injection

## Files

- `env/.env.dev.example`
- `env/.env.stage.example`
- `env/.env.prod.example`

Use these files as templates only; do not commit real secret values.

## Config vs secrets contract

- **Config (committable):** endpoint hostnames, feature toggles, default ports, profile labels.
- **Secrets (non-committable):** passwords, API tokens, HMAC keys, bearer secrets.

Secrets must be injected via:

- local shell export (dev only),
- CI/CD secret manager,
- Kubernetes Secret objects.

## Upload scanner configuration (Stage 7A.2)

The File Engine API validates scanner settings before initializing storage. The scan gate is mandatory; invalid configuration is a startup error, not a fallback to a simulated scanner.

| Setting | Default (unset or blank) | Accepted values |
| :-- | :-- | :-- |
| `UPLOAD_REQUIRE_CLEAN_SCAN` | `true` | `true` only; false or malformed values reject startup, including in dev/test. |
| `MALWARE_SCANNER_TYPE` | `clamav` | `clamav`, or `stub` only with explicit `ENV_PROFILE=dev` or `ENV_PROFILE=test`. Unknown types reject startup. |
| `ENV_PROFILE` | No implicit dev/test | Only dev/test permit explicit stub; stage/prod, unset or unknown do not. |
| `MALWARE_SCANNER_ADDR` | `127.0.0.1:3310` | When ClamAV is selected, a non-empty host and numeric port 1–65535 (IPv6 in brackets). |
| `MALWARE_SCANNER_TIMEOUT_MS` | `3000` | When ClamAV is selected, positive integer milliseconds within Go duration range. |

Type, profile and enforcement values are trimmed and case-insensitive. Blank values use the secure defaults. A valid scanner endpoint configuration does not demonstrate connectivity or trust: a connection or scan failure must keep content unpublished. The stub checks path names rather than bytes and is never evidence of malware detection. Compose and kind are explicitly development-only fixtures.

Stage/prod examples select ClamAV and illustrate endpoint settings, not a fully configured scanner service. Operators must provision a trusted scanner on a restricted network and configure ClamAV INSTREAM limits (including `StreamMaxLength`) to accommodate the maximum accepted upload size and verify actual scan behavior. The File Engine streams a private checksum-verified snapshot; no shared filesystem mount is required. ClamAV TCP does not authenticate the peer or encrypt traffic, so restrict access to trusted networks or protect the connection separately. Budget private temporary disk space for concurrent snapshots and monitor cleanup; a process crash can leave temporary files. Live S3/GCS publication behavior requires adapter-specific validation. The shell runtime-wiring check below does not validate scanner settings; the Go API does. Do not repurpose the development profile or stub for real data.

## Required prod-like wiring

The script `scripts/check-runtime-wiring.sh` enforces required env in prod-like mode, including:

- OIDC/JWT validation wiring,
- OTEL exporter endpoint,
- immutable audit sink configuration,
- governance source envelope and HMAC key.

Run:

```bash
./scripts/check-runtime-wiring.sh --profile prod
```
