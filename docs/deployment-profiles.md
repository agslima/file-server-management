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

## Control-plane caller identity (E2.1)

Laravel forwards the caller's bearer credential without decoding claims.
The File Engine is the verification and authorization boundary. Configure
its trusted issuer, audience, JWKS and actor claim consistently. Do not
configure a development HMAC secret in stage/prod. The Laravel login
scaffold and service-bearer substitution are available only with both
`ENV_PROFILE=dev` or `test` and `FILE_ENGINE_DEMO_AUTH=true`. Unset,
unknown, stage and prod profiles deny demo login and prohibit substitution,
even when the flag is true. Secure routes require a caller bearer and reject
the configured shared demo credential. Root Compose explicitly selects
the isolated development fixture. Do not deploy that fixture to stage/prod.
Use an IdP client with separately verified user access tokens.
Task status ownership is a separate E2.2 guarantee.

## Local storage publication

For `STORAGE_BACKEND=local`, use a dedicated, case-sensitive Unix filesystem
with a trusted `FILE_BASE_ROOT` and trusted parent directories. Keep tenants
and other services off the raw volume. Do not expose it through a static
server or create nested mounts or aliases into it. Use the same service UID
for File Engine processes sharing the volume.

Reserve `FILE_BASE_ROOT/.fsm-private` exclusively for File Engine writes.
Check for existing data at this location before upgrading. File Engine
creates the directory with mode `0700` and rejects a symlink, wrong owner
or unsafe permissions. Scratch files use mode `0600`. Publication and
moves require same-filesystem rename. A cross-device operation fails.
Object paths cannot traverse symlinks.

Drain older writers before rollout. Investigate any legacy `.tmp-*` files
in tenant directories against audit records before moving or deleting them.
Users can legitimately own files with that prefix. Monitor private scratch
space separately from tenant quotas. After a crash, stop all writers using
the volume and confirm no active writer owns a file before reclaiming it.
Never use age alone to identify an orphan. Quarantine staging and scan
snapshots have separate lifecycles.

Local upload recovery requires a persistent volume supporting extended
attributes in the `user.*` namespace, directory fsync and advisory directory
locks shared by every writer. Test these on the actual mount. A failed
generation stamp blocks publication. Drain all older processes before
upgrading or rolling back. Use the same governance policy on every instance.
External writers or independent replicas with different policy state invalidate
the cleanup guarantee.

Back up `.fsm-private/receipts` with the volume. Receipts contain actor,
tenant and path metadata. Keep them private and exclude them from scratch
reclamation. Completed receipts support replay and accumulate until an
operator-approved retention procedure is available. Monitor inode and disk
usage. A rollback to an older binary requires suspending replay and TTL
sweeps until all outstanding operations are reconciled.

## Upload scanner configuration (Stage 7A.2)

The File Engine API validates scanner settings before initializing storage. The scan gate is mandatory; invalid configuration is a startup error, not a fallback to a simulated scanner.

| Setting | Default (unset or blank) | Accepted values |
| :-- | :-- | :-- |
| `UPLOAD_REQUIRE_CLEAN_SCAN` | `true` | `true` only; false or malformed values reject startup, including in dev/test. |
| `MALWARE_SCANNER_TYPE` | `clamav` | `clamav`, or `stub` only with explicit `ENV_PROFILE=dev` or `ENV_PROFILE=test`. Unknown types reject startup. |
| `ENV_PROFILE` | No implicit dev/test | Only dev/test permit explicit stub; stage/prod, unset or unknown do not. |
| `MALWARE_SCANNER_ADDR` | `127.0.0.1:3310` | When ClamAV is selected, host and numeric port 1–65535 (IPv6 in brackets). Only literal loopback IPs can omit mTLS. |
| `MALWARE_SCANNER_TLS_CA_FILE` | unset | PEM trust bundle for the scanner server. |
| `MALWARE_SCANNER_TLS_CERT_FILE` | unset | PEM client certificate chain for File Engine. |
| `MALWARE_SCANNER_TLS_KEY_FILE` | unset | Matching PEM private key. |
| `MALWARE_SCANNER_TIMEOUT_MS` | `3000` | When ClamAV is selected, positive integer milliseconds within Go duration range. |

Type, profile and enforcement values are trimmed and case-insensitive. Blank values use the secure defaults. A valid scanner endpoint configuration does not demonstrate connectivity or trust: a connection or scan failure must keep content unpublished. The stub checks path names rather than bytes and is never evidence of malware detection. Compose and kind are explicitly development-only fixtures.

### Scanner transport (TB5)

Before changing the listener or removing a shared mount, rehearse the
[scanner rollback gate](runbooks/malware-gate-operations.md#scanner-rollback-gate)
with the exact fallback image and proposed storage layout. Defer cutover if
the fallback cannot scan safely.

Every DNS name (including `localhost`) and non-loopback IP requires all three TLS files. Only a trusted process on literal loopback (for example `127.0.0.1:3310` or `[::1]:3310`) may use plaintext. Supplying any TLS setting enables mandatory mTLS even there. Never forward a plaintext loopback connection over the network. A private subnet alone is insufficient.

Before upgrading a remote deployment, provision an mTLS listener alongside clamd. The stage and production examples use port 3311. Bind the raw clamd port to loopback in the scanner's network namespace and expose only the TLS listener. Require and verify File Engine client certificates, restrict allowed identities, and issue a server certificate whose DNS or IP SAN matches the configured address. Mount the three files read-only, restrict the key to the service identity and restart after rotation. The client requires TLS 1.3 and checks the server against the configured CA. Verify a scan succeeds with the approved identity and fails with an untrusted client or mismatched server name. There is no plaintext retry.

Configure ClamAV INSTREAM limits (including `StreamMaxLength`) for the maximum upload size and verify actual scan behavior. The File Engine streams a private checksum-verified snapshot without a shared filesystem mount. Budget private temporary disk space for concurrent snapshots. The temporary filesystem must support unlinking an open file before the engine copies any payload bytes. The space remains allocated until the descriptor closes. Live S3/GCS publication behavior requires adapter-specific validation. The shell runtime-wiring check below does not validate scanner settings. The Go API does. Do not repurpose the development profile or stub for real data.

Before enabling [local stage recovery](runbooks/malware-gate-operations.md#local-stage-recovery), verify that the volume supports file locking, extended attributes for both generation and owner records, and durable rename and sync. Upgrade all writers and sweepers sharing the volume together.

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

### Laravel to File Engine transport

Stage and prod templates select HTTPS for both public and administrative
File Engine URLs. Mount the issuing CA bundle read-only at
`FILE_ENGINE_CA_BUNDLE` in Laravel. The certificate must identify the hostname
in those URLs. An empty CA setting uses the system trust store. Certificate
verification is enforced and upstream redirects are not followed.

Deploy `infra/file-engine-tls/nginx.conf` beside File Engine in the same pod
or network namespace, with a server certificate and private key supplied by
deployment secrets. Bind File Engine's HTTP listener to `127.0.0.1:8080`
and expose only proxy port 8443 through the internal Service. Mount the
proxy configuration and certificates read-only. Laravel must resolve
`file-engine.internal` to that Service. Restrict network policy to authorized
Laravel pods and operator clients. Never expose the loopback upstream through
a second Service or host port.

HTTPS authenticates the upstream using its certificate. The forwarded caller
bearer remains the request identity checked by File Engine. Local Compose and
kind fixtures remain development examples and must not be used as stage/prod
deployments. Only explicit dev/test profiles permit HTTP. Unknown or missing
profiles require HTTPS. There is no plaintext transport override.
