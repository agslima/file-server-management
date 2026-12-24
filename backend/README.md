# Backend (Laravel API scaffold)

The Docker development server runs `api.php`, which boots Laravel through
`bootstrap/app.php`. Register HTTP endpoints in [routes/api.php](routes/api.php).
The API has no `/api` prefix. Check readiness with `GET /healthz`.

Folder, upload and task requests keep the existing demo service credential
when configured. Move, delete and quarantine restore forward the caller's
Authorization header to the File Engine for admin authorization. The demo
`/login` response does not grant File Engine access.

## Local mutation drill

From the repository root, use the Compose development token only against the
local stack. The drill uploads test data, moves and deletes the clean file,
and expects the infected file to remain quarantined.

```bash
docker compose up -d --build backend
./scripts/wait-for-http.sh http://localhost:8080/readyz 120
./scripts/wait-for-http.sh http://localhost:8081/healthz 120
./scripts/e2e/mutation_surface.sh
```

With the default URL (`http://localhost:8081`), the script runs authenticated
mutation requests inside the Compose backend using its development credential.
An explicit `MUTATION_BEARER_TOKEN` takes precedence and is required for any
other `BACKEND_URL`. Supply it through your environment. With an explicit token,
use HTTPS unless the HTTP host is `localhost`, `127.0.0.1`, or `[::1]`.

## Local checks

```bash
cd backend
composer install
./scripts/smoke.sh
```

Host PHP must be `>=8.4.1` (Symfony 8 / PHPUnit 13 requirement). If your local PHP is older, run checks in Docker:

```bash
docker compose run --rm --no-deps backend sh -lc 'composer install --no-interaction && ./vendor/bin/phpunit -c phpunit.xml'
```

These tests validate controller behavior for the thin vertical slice contract.
