# Carpooly Backend

The Go API behind [carpooly.app](https://carpooly.app), a web app for organizing
school and work carpools. The frontend lives in
[Carpooly-Web](https://github.com/PickleDev1/Carpooly-Web).

## How it fits together

```
Next.js app (Vercel) --HTTPS + Clerk session token--> Go API (Cloud Run) --> PostgreSQL (Cloud SQL)
```

- **API:** Go, gorilla/mux, pgx
- **Sign-in:** Clerk session tokens, verified on every protected request
- **Permissions:** `pkg/handlers/access.go` checks that callers may touch the
  carpool, ride, schedule or account they ask for
- **Matching:** scores potential carpools by route, schedule and preferences. It uses
  Google Maps when a key is set, and straight-line distance otherwise

## Run it locally

You need Go 1.23+ and PostgreSQL.

```bash
createdb carpool
for f in migrations/*.sql; do psql -v ON_ERROR_STOP=1 -f "$f" carpool; done
```

Create a `.env` file (it is gitignored):

```bash
ENV=local
DB_HOST=localhost
DB_PORT=5432
DB_USER=postgres
DB_PASSWORD=...
DB_NAME=carpool
CLERK_SECRET_KEY=...       # from the Clerk dashboard, development instance
WEBHOOK_SECRET=...         # optional
GOOGLE_MAPS_API_KEY=...    # optional
```

Then `go run .` and open http://localhost:8080/health.

## Test

```bash
createdb carpool_test
for f in migrations/*.sql; do psql -v ON_ERROR_STOP=1 -f "$f" carpool_test; done
TEST_DATABASE_URL="postgres://postgres@localhost:5432/carpool_test?sslmode=disable" go test ./...
```

The API test walks through sign-up, creating a carpool, inviting people and
joining, and checks that outsiders are refused at each step.

## Deploy

- `deploy-prod.sh` builds the current commit and updates the live Cloud Run service.
  It leaves the service's settings and secrets alone, and prints an undo command.
- `btpd-dev.sh` deploys the development service. Its keys come from Google Secret
  Manager; the script lists the names it needs.

Both need Docker and a signed-in `gcloud`.
