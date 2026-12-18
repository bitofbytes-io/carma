# Carma - Architecture

Carma follows the **dined pattern**: a single Go binary serving server-rendered HTML
enhanced with HTMX, deployed as one Docker image to the crystal1 Swarm. It borrows
two pieces from noted: the NFS-backed asset store for receipt files and the
automatic migration job in the deploy hook.

## Stack

| Layer | Choice | Precedent |
|---|---|---|
| Language | Go (latest stable, currently 1.27.x) | dined |
| HTTP router | chi (`github.com/go-chi/chi/v5`) | dined, noted |
| Frontend | Server-rendered HTML + HTMX (`static/htmx.min.js`), hand-authored CSS | dined |
| Database | PostgreSQL on bahamut (`192.168.1.2:8432`), database `carma` | both |
| Data access | Raw SQL via pgx/v5 (`pgxpool`), no ORM | both |
| Migrations | Numbered SQL files, embedded, applied by a `carma-migrate` binary at deploy time | noted |
| Auth | Google OAuth/OIDC + email allowlist + hashed cookie sessions | dined |
| File storage | Opaque-key filesystem store on NFS volume (`/data/assets`) | noted |
| Export | `encoding/csv` (stdlib) and XLSX via `github.com/xuri/excelize/v2` | new |
| Email | stdlib SMTP over implicit TLS, password via `carma_smtp_password` | new |

### Why a monolith + HTMX and not an SPA

The UI is forms, sortable tables, file uploads, and status lists - all of which
dined already does well with HTMX. A single image means one Dockerfile, one CI
build, one Swarm service, and no CORS/API-versioning concerns. Noted needed Angular
for its interactive PDF reader; carma has no equivalent complexity.

## Runtime topology

```mermaid
flowchart LR
  Browser -->|"HTTPS carma.bitofbytes.io"| Traefik["Traefik v3 on crystal1 (ACME LE)"]
  Traefik -->|"http://carma:4700"| App["proxy_carma x3 (Go + HTMX)"]
  App --> PG[("Postgres @ bahamut:8432, db carma")]
  App --> NFS["NFS volume carma_assets -> bahamut /volume1/carma-assets"]
  App --> SMTP["SMTP relay (overdue reminders)"]
```

- **Port:** 4700 (dined uses 4600, noted 8080; each app gets its own).
- **Replicas:** 3, spread across nodes, start-first rolling updates with rollback on
  failure (same `deploy:` block as dined/noted).
- **Traefik:** file-provider router (no Swarm labels), `Host(carma.bitofbytes.io)`,
  `websecure` entrypoint, `le` cert resolver, `secure-headers` +
  `private-app-limit` middlewares. See [INFRA.md](INFRA.md).
- **Health:** `GET /health` returns 200 `ok` with no auth (process up); used by the
  Dockerfile HEALTHCHECK and the deploy hook.
- **Readiness:** `GET /ready`, also unauthenticated, pings Postgres and stats
  `ASSET_ROOT/objects` within 2 s. It returns 200
  `{"status":"ok","db":"ok","assets":"ok"}`, or 503 with `"status":"degraded"` and
  `"error"` on each failed check. Failure causes are logged, never returned. Stack
  healthchecks and Uptime Kuma move to `/ready` in `home_swarm` (BOB-13).

## Entry points

- `cmd/carma` starts HTTP handling in `internal/server` and schedules background
  jobs. `internal/ui` renders pages and HTMX fragments. `internal/repository`
  owns PostgreSQL queries and `internal/assets` stores uploads.
- `cmd/carma-reminders` runs the email, digest and recall jobs on demand.
  It shares `internal/reminderemail`, `internal/mailer` and `internal/recallcheck`
  with the server.
- `cmd/carma-migrate` applies the embedded SQL in `migrations`.

## Request handling

- Full page loads render complete templates; HTMX requests (`HX-Request` header)
  render partials (e.g. the records table body after a filter change, the reminder
  panel after logging a record).
- Mutations are form POSTs. The router wraps every request in the standard
  library's `http.CrossOriginProtection` (Go 1.25+) to guard cookie-authenticated
  form posts against CSRF. Safe methods (GET, HEAD, OPTIONS) always pass. For
  other methods it checks `Sec-Fetch-Site` first (`same-origin` and `none` pass,
  anything else is rejected with 403), and falls back to comparing the `Origin`
  host with the request `Host` when that header is absent. If both `Origin` and
  `Sec-Fetch-Site` are missing, the request is allowed: it is assumed not to come
  from a browser (or from a browser too old to send either header), so there is
  no cross-origin signal to reject. The session cookie is `SameSite=Lax` as an
  additional layer, and there is no `Referer` fallback.
- Records list querying (search/sort/filter) is one parameterized SQL query; the
  same query feeds both the HTML table and the CSV export, so exports always match
  the on-screen view.

## File storage (receipts, vehicle photos)

Ported from noted's `internal/assets`:

- `Store` interface with a `LocalStore` implementation rooted at `ASSET_ROOT`
  (`/data/assets` in prod, `.local/carma-assets` locally).
- Keys are opaque: `ab/<uuid>.<ext>` (two-hex-char shard directory). The DB maps
  keys to original filenames and content types.
- Upload path: multipart form → magic-byte sniff (`%PDF-`, JPEG/PNG/WebP/HEIC
  signatures) → size check (25 MiB cap via `MAX_UPLOAD_BYTES`) → write to a
  `temporary/` staging dir → fsync + rename into `objects/` → insert `attachments`
  row in the same request.
- Download path: `http.ServeContent` for byte-range support (large PDFs on iOS).
- Deletes remove the DB row first, then best-effort remove the file.
- Durability: the volume is an NFS export on bahamut covered by the existing
  Hyper Backup job, same as noted's `/volume1/noted-assets`.

## Reminder engine

Due status is **computed, never stored**, so it can't drift:

```mermaid
flowchart TD
  R[Reminder: vehicle + service type + interval] --> B{Any record of this type?}
  B -->|no| F[Use immutable created date and starting odometer snapshot]
  B -->|yes| L[Use latest matching record date and odometer]
  F --> T{"baseline date + months <= today?"}
  F --> M{"effective odometer >= baseline odometer + miles?"}
  L --> T
  L --> M
  T -->|yes| DUE2[Overdue]
  M -->|yes| DUE2
  T -->|"within 30 days"| SOON[Due soon]
  M -->|"within 500 miles or projected within 30 days"| SOON
  T -->|no| OK[OK]
  M -->|no| OK
```

One SQL query joins reminders to the latest matching record and the vehicle's
effective odometer (the greater of its manually maintained current odometer and
record readings); the handler classifies each row as overdue / due soon / ok. A
reminder snapshots the effective mileage when first created. Edits preserve a
known starting value, including zero. If a mileage interval is added without a
starting value, it uses the current reading or waits for the first one. A matching
service record takes precedence. For older reminders missing a starting value,
the UI prompts the user to save after checking the mileage.

Every read of current state uses the household date (`APP_TIMEZONE`) as an
inclusive as-of boundary, so a record dated after today counts only once its date
arrives. The repository's `mileageAsOfExpr` is the one definition of a vehicle's
mileage through a date: records and check-ins dated after it are ignored, and so is
a saved vehicle mileage dated after it. Reminder lists, service baselines, vehicle
cards and pages, the record form's default mileage, warranty checks, check-in
validation, the starting mileage of a new or pending reminder, mileage snoozes, the
dashboard forecast, and both email runners all read through it. Snoozes follow the
same rule. A matching service dated through today clears a snooze when it is saved.
A service dated later leaves the snooze in place, and `reminder.Evaluate` ends it
once the service date passes the date the snooze was set (`reminders.snoozed_on`).
Editing or deleting a record first clears any snooze that such a service has
already ended by today, so a later change to that service cannot revive it. The
forecast treats a snooze as a deferral: the reminder's next service is dated no
earlier than the snooze ends, and its repeats are counted from there.
The vehicle spend card is the exception: its all-time totals include records
dated ahead, as they did before.

Mileage intervals are also projected to a date. A second query loads the last 12
months of each vehicle's `odometer_readings` and record mileages, and
`reminder.estimateMileage` fits a least-squares line through them (at least two
points spanning 14 days, with increasing mileage). The projected due date is
`today + miles left / miles per day`; a projection within 30 days makes the reminder
due soon, but only an actual reading makes it overdue, so email is unaffected.

## Email reminders

- `internal/reminderemail.Runner` runs at startup and daily (via `internal/schedule.Every`); it takes a Postgres session advisory lock
  (`pg_try_advisory_lock`) so only one of the 3 replicas sends.
- For each enabled, overdue reminder: skip if a `reminder_notifications` row exists
  within the last 30 days; otherwise send and log.
- `internal/mailer`: authenticated SMTP over certificate-verified implicit TLS.
  Separate configuration fields keep the password in a password-only `*_FILE` secret.
  `REMINDER_EMAIL_ENABLED=false` leaves the reminder and digest schedulers off.
- Email content: vehicle, service type, baseline (last done date/mileage), what
  triggered it (time or mileage), and a link to the vehicle page.
- `internal/reminderemail.DigestRunner` (on whenever reminder email is, same SMTP
  settings) checks hourly, under its own advisory lock, whether this week's digest
  is due: from 08:00 household time on Monday, one email per week lists every overdue and
  due-soon reminder (including projected mileage dates) grouped by vehicle, overdue
  first. It leads with open NHTSA recalls and links to NHTSA's VIN lookup
  for valid VINs and `PUBLIC_URL/vehicles/{id}#recalls` for dismissal.
  Only recall entries require a lookup matching the current year, make,
  model, trim, VIN and matching version. Blank trim and VIN values match
  identical blanks. Maintenance can go out while a refresh is pending,
  leaving newly verified recalls eligible in a later week.
  The reservation transaction locks the vehicle rows, rechecks the list
  and commits the `reminder_digests` row before SMTP. The digest reuses
  its leader connection to hold `KEY SHARE` on the affected vehicles and
  `SHARE` on their recall rows through handoff. This blocks corrections and
  direct dismissals from older replicas during a rolling update. Migration
  014 upgrades the lock for an active-to-archived transition, including
  a plain update by an older archive handler. Mileage and service writes
  use `NO KEY UPDATE` and can proceed. New handlers
  release their pool slots between attempts to obtain a stronger lock.
  A lost leader connection can release the row locks early. Senders from
  older releases retain their previous behavior until drained.
  A changed list rolls back the reservation and triggers one rebuild.
  A second change defers the entire digest to the next run, keeping the
  weekly slot available for maintenance and the changing recall entries.
  A definite rejection releases the week. Losing the final reply keeps
  the week reserved and logs the message ID. The sender records `sent_at`
  and inserts `recall_notifications` together only after relay acceptance.
  A failed write gets one independent retry with the same message ID.
  A later week's failed attempt cannot erase a late confirmation.
  A new unconfirmed send creates no campaign rows, leaving open recalls
  eligible in a later week. Existing rows remain excluded even if NHTSA
  drops and relists a campaign. This preserves explicit baselines, confirmed
  sends and ambiguous legacy notifications that could represent a corrected
  vehicle's baseline. A week with nothing to report is never
  recorded, so a later check that week still sends once something comes due or a
  recall is found.

## NHTSA recalls and VIN decode

Always on; both NHTSA APIs are public and keyless, so the containers only need
outbound HTTPS to `vpic.nhtsa.dot.gov` and `api.nhtsa.gov`.
- `internal/nhtsa`: VIN decode via vPIC (`DecodeVinValues`) and recall campaigns via
  `api.nhtsa.gov/recalls/recallsByVehicle` (make, model, model year).
- `POST /vehicles/vin-decode` (htmx) re-renders the form's identity fields filled in
  from vPIC, keeping what was typed when the VIN can't be decoded.
- `internal/recallcheck.Runner` runs at startup and every 6 hours under its own
  advisory lock. It checks vehicles never checked, last checked over 7 days ago, or
  whose year, make, model, trim, VIN or matching version changed since the last
  check (`vehicle_recall_checks`), and replaces
  their `vehicle_recalls` rows. Dismissals (`recall_dismissals`) and notifications
  (`recall_notifications`) are kept apart from those rows, so a campaign NHTSA drops
  and lists again stays dismissed and is not announced twice. A failed fetch is retried on the next run. A vehicle's first check
  for a year, make, and model is its baseline: those campaigns are recorded as
  already notified (they show on the vehicle page right away), so the digest emails
  only campaigns NHTSA adds later. Migration 008 does the same for campaigns stored
  before recall emails existed. `carma-reminders --check-recalls` runs one check by
  hand.
- Campaigns cover a model year rather than a VIN, so the vehicle page lets the
  household dismiss (and restore) each one. Undismissed campaigns show in the
  dashboard's "Needs attention" as one row per vehicle.

## Configuration

The reference below follows [`internal/config/config.go`](../internal/config/config.go).
Defaults are the loader's defaults, not production stack values. The
[`Dockerfile`](../Dockerfile) supplies `PORT=4700` and `ASSET_ROOT=/data/assets`;
`make run` supplies `APP_ENV=development` and `AUTH_MODE=development` for local
use. Production settings and secret mounts belong to `home_swarm/carma-stack.yml`,
as described in [INFRA.md](INFRA.md), rather than this table.

### Loading and secret precedence

The **Loader** column distinguishes four behaviors. A `_FILE` variable contains a
file path, not the setting's value. Only `env` and `envOrFile` rows support the
matching `_FILE` companion shown in the table; direct reads do not.

- **`env`**: a nonempty `NAME_FILE` path is tried first. A successful read wins,
  with surrounding whitespace removed from the contents, even if the result is
  empty. Any read error is ignored, falling back to nonempty `NAME`, then the
  code default. Direct environment values are not trimmed by this helper.
- **`envOrFile`**: nonempty `NAME` wins, without trimming. Otherwise the loader
  reads `NAME_FILE`, or the row's default secret path when no path is set. A
  missing file returns an empty value; it does not retry the default path after
  an explicit path fails. Other read errors and empty/whitespace-only file
  contents fail loading. Successful file contents are trimmed. `Load()` requires
  a database URL, and Google mode additionally requires both OAuth values.
- **Direct**: only the named environment variable is read with `os.Getenv`.
  There is no `_FILE` alternative or implicit secret path. Per-setting trimming
  and validation are described below.
- **Required file**: `SMTP_PASSWORD_FILE` is a mandatory explicit path when email
  is enabled. The path and contents are trimmed; a missing path, any read error,
  or an empty secret fails loading. It has no default secret path or direct
  password fallback.

| Variable (and supported file companion) | Code default / fallback | Loader | Purpose and requirements |
|---|---|---|---|
| `APP_ENV`, `APP_ENV_FILE` | `development` | `env` | `production` (case-insensitive) always enables Secure cookies and forbids development auth. |
| `PORT`, `PORT_FILE` | `4700` | `env` | HTTP listen port. |
| `AUTH_MODE`, `AUTH_MODE_FILE` | `google` | `env` | Must be exactly `google` or `development`; development mode is rejected in production. |
| `DATABASE_URL`, `DATABASE_URL_FILE` | No value; default file `/run/secrets/carma_database_url` | `envOrFile` | PostgreSQL DSN; required. |
| `AUTH_GOOGLE_CLIENT_ID`, `AUTH_GOOGLE_CLIENT_ID_FILE` | No value; default file `/run/secrets/carma_google_client_id` | `envOrFile` | OAuth client ID; required in Google mode. |
| `AUTH_GOOGLE_CLIENT_SECRET`, `AUTH_GOOGLE_CLIENT_SECRET_FILE` | No value; default file `/run/secrets/carma_google_client_secret` | `envOrFile` | OAuth client secret; required in Google mode. |
| `AUTH_GOOGLE_REDIRECT_URL`, `AUTH_GOOGLE_REDIRECT_URL_FILE` | `http://localhost:4700/api/auth/google/callback` | `env` | OAuth callback URL; an HTTPS scheme also enables Secure cookies outside production. |
| `AUTH_GOOGLE_ALLOWED_EMAILS` | Empty list | Direct | Comma-separated addresses; entries are trimmed, lowercased, and empty entries discarded. Google mode requires at least one email or domain entry. |
| `AUTH_GOOGLE_ALLOWED_DOMAINS` | Empty list | Direct | Comma-separated domains, normalized like the email list; either or both allowlists may be populated. |
| `SESSION_TTL`, `SESSION_TTL_FILE` | `2160h` (90 days) | `env` | Session lifetime; must parse as a positive Go duration. |
| `APP_TIMEZONE`, `APP_TIMEZONE_FILE` | `America/New_York` | `env` | Household IANA time zone for dates, reminder scheduling, and migration dates. Invalid zones and `Local` (case-insensitive) are rejected; tzdata is embedded. |
| `ASSET_ROOT`, `ASSET_ROOT_FILE` | `.local/carma-assets` | `env` | Receipt and vehicle-photo storage root; the image overrides the default to `/data/assets`. |
| `MAX_UPLOAD_BYTES`, `MAX_UPLOAD_BYTES_FILE` | `26214400` (25 MiB) | `env` | Per-file upload limit; must be a positive base-10 integer fitting `int64`. |
| `MAX_MULTIPART_BYTES`, `MAX_MULTIPART_BYTES_FILE` | `134217728` (128 MiB) | `env` | Total multipart request limit; must fit `int64` and be strictly greater than `MAX_UPLOAD_BYTES`. |
| `METRICS_ADDR`, `METRICS_ADDR_FILE` | `:9464` | `env` | Separate internal Prometheus listener address, trimmed after loading. `off` (case-insensitive) disables it. |
| `REMINDER_EMAIL_ENABLED`, `REMINDER_EMAIL_ENABLED_FILE` | `false` | `env` | Go boolean; enables both overdue reminder emails and the weekly digest. Controls whether the SMTP and public-URL settings below are loaded and validated. |
| `SMTP_HOST` | None | Direct | Required when email is enabled; trimmed `host:port`, with both host and port nonempty. No port is supplied automatically. |
| `SMTP_USERNAME` | None | Direct | Required when email is enabled; trimmed SMTP authentication username. |
| `SMTP_PASSWORD_FILE` | None | Required file | Required when email is enabled; path to a password-only file, such as a mounted `/run/secrets/carma_smtp_password`. This example path is not a default. |
| `SMTP_PASSWORD` | Unsupported | Direct | Any nonempty value is rejected when email is enabled, even if `SMTP_PASSWORD_FILE` is also set. |
| `SMTP_FROM_ADDRESS` | None | Direct | Required when email is enabled; trimmed, plain valid email address, without a display name. |
| `SMTP_FROM_NAME` | None | Direct | Required when email is enabled; trimmed sender display name. |
| `SMTP_TLS_MODE` | None | Direct | Required when email is enabled; trimmed and lowercased, then must equal `implicit`. STARTTLS and plaintext modes are not accepted. |
| `PUBLIC_URL` | None | Direct | Required when email is enabled; trimmed and trailing slashes removed. Must be an HTTPS origin with a host, no user information, non-root path, query string, or fragment; used for links in emails. |

When email is enabled, all seven SMTP/public-URL fields (including the loaded
password) must be nonempty and contain no embedded CR or LF. When disabled, the
loader does not read or validate those fields or reject `SMTP_PASSWORD`.
`SMTP_PASSWORD_FILE` is the only supported password input for enabled email;
it is not interchangeable with the `envOrFile` database/OAuth convention.

The web server and reminder command use `Load()`. The migration command only
loads `DATABASE_URL` and `APP_TIMEZONE` through `LoadDatabaseURL()` and
`LoadLocation()`, so it does not require OAuth or SMTP configuration. The removed
`NHTSA_ENABLED` and `REMINDER_DIGEST_ENABLED` flags are ignored: NHTSA features
are always on, and the digest follows `REMINDER_EMAIL_ENABLED`.

## CI/CD pipeline

Cloned from dined's single workflow (`ci.yml`), which is the simpler of the two
precedents and sufficient for one image:

```mermaid
sequenceDiagram
  participant GH as GitHub Actions (ubuntu-26.04-arm)
  participant TS as Tailscale (tag:ci)
  participant REG as registry.tail209cfc.ts.net
  participant CR as crystal1 post-receive hook
  participant SW as Swarm proxy_carma

  GH->>GH: test, vet, build, govulncheck
  GH->>TS: join tailnet, ping manager
  GH->>REG: buildx push carma:<shortsha> (linux/arm64/v8)
  GH->>CR: ssh git push -o image-digest=<built digest> -> /srv/git/carma-ci.git
  CR->>REG: wait for the manifest of that digest
  CR->>SW: run carma-migrate as one-shot Swarm job
  CR->>SW: docker service update --with-registry-auth proxy_carma
  CR->>SW: verify health, rollback on failure
```

Validation also runs for pull requests, manual dispatches, and at 09:17 UTC every
Monday. Image publication and deployment remain restricted to pushes on `main`, so
manual and scheduled validation runs cannot deploy.

The post-receive hook is noted's variant (migration job + rollback) adapted to a
single service. Stack file, Traefik routes, and the hook live in `home_swarm`, not
this repo - see [INFRA.md](INFRA.md).

## Local development

- `make db-up` - local Postgres via a small `compose.local.yml` (host port 5435 to
  avoid colliding with noted's 5434). `make run` needs it.
- `make migrate` - apply migrations locally.
- `make run` - the app against local Postgres, in dev auth mode with a seeded local
  user (noted's `AUTH_MODE=development` idea) so Google OAuth isn't required to hack
  on the UI.
- `make test-integration` - start local Postgres and run every test against it.
  `make test` skips the Postgres-backed tests unless `CARMA_TEST_DATABASE_URL` is
  set; CI sets it and fails those tests if it is missing.
- Assets land in `.local/carma-assets` (gitignored).
- `local.mk` (gitignored) for developer-specific overrides, per dined convention.
