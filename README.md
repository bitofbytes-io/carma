# Carma

A self-hosted vehicle maintenance tracker for the household, planned for
`https://carma.bitofbytes.io`. Track maintenance and repair records across every
car in the garage, attach receipts, get reminded when routine service is due, and
export the history when it's time to sell.

**Status: MVP implemented.** The repository contains the Go/HTMX application,
PostgreSQL migrations, filesystem-backed receipt storage,
container build, and CI workflow described by the project plan.

## Local development

Requirements: Go 1.27.5 or later and Docker. Race-enabled tests also require
`CGO_ENABLED=1`, a [supported OS/architecture](https://go.dev/doc/articles/race_detector#Requirements),
and an installed C compiler on non-macOS systems.

Carma always runs on PostgreSQL: start the
local database with `make db-up` and apply migrations with `make migrate` before
`make run`. Then open `http://localhost:4700` and use the clearly labeled local
developer login. Uploads are written below `.local/carma-assets`; configuration
rejects development auth when `APP_ENV=production`.

Production configuration uses Google OIDC and requires a verified email to match
`AUTH_GOOGLE_ALLOWED_EMAILS` or `AUTH_GOOGLE_ALLOWED_DOMAINS`. The allowlist is
rechecked on every request, so removing an address revokes its existing sessions,
and reminder emails go only to allowlisted users. Expired sessions are purged at
startup and daily.

Due dates, reminder emails, and new-record date defaults use the household
calendar date in `APP_TIMEZONE` (an IANA zone name, default `America/New_York`);
an invalid zone fails startup.

Email reminders are disabled by default. Production enables them with
`REMINDER_EMAIL_ENABLED=true` and:

```text
SMTP_HOST=mail.bitofbytes.io:465
SMTP_USERNAME=carma
SMTP_PASSWORD_FILE=/run/secrets/carma_smtp_password
SMTP_FROM_ADDRESS=carma@bitofbytes.io
SMTP_FROM_NAME=Carma
SMTP_TLS_MODE=implicit
PUBLIC_URL=https://carma.bitofbytes.io
```

When enabled, incomplete configuration fails startup. The scheduler runs at startup
and every 24 hours, sends only overdue reminders through certificate-verified implicit
TLS, and coordinates replicas with a PostgreSQL advisory lock. Successful deliveries
are audited and suppress repeats for the exact rolling prior 30 days. The image also
provides `/app/carma-reminders` with `--dry-run` and `--reminder-id <uuid>`.
For production proofs, add `--require-recipient-count <n>` to a targeted run; it
compares only the normalized recipient count and refuses to send or audit on a
mismatch. Recipient addresses cannot be supplied or overridden through the CLI.

Reminder email also sends a weekly digest over the same SMTP settings: from
Monday 08:00 household time, one summary per week of every overdue and due-soon
reminder grouped by vehicle, led by any NHTSA recalls found since the last digest.
Dismissed recalls are excluded. A campaign links to NHTSA's lookup for the
vehicle's VIN (when valid) and to the vehicle page, where it can be dismissed.
Preview the digest with `/app/carma-reminders --digest --dry-run`. Use `--digest`
alone to send it once the week is eligible and there is something to report.

Only recall entries need a matching lookup. After a correction, campaigns
for that vehicle wait for a fresh check. Maintenance and other eligible
recalls can still use this week's slot. A campaign verified after that send
can appear in the next weekly digest. If the list changes twice while the
sender prepares a message, it defers the entire digest to the next run and
leaves the weekly slot available.

Carma reserves the week before contacting the relay. For messages with
recalls, corrections, archive requests, dismissals and refreshes on the
affected vehicles wait through the SMTP handoff. Check-ins and service
record updates can continue.
A definite rejection releases the week for retry. If the final SMTP reply
is lost, check the relay logs using the logged message ID. The CLI reports
`unconfirmed=true` and exits with an error. After relay acceptance Carma
retries a failed database write once without resending the email.

Losing the final reply or failing both database writes leaves the week
reserved. With this sender an open recall without a confirmed send can
appear again in a later week, even if the first message arrived. Confirmed
campaigns stay excluded.

**Legacy notifications and rollback**

Older versions wrote notifications before sending. An unconfirmed row
might also represent a baseline after a vehicle correction. Both versions
keep these campaigns out of automatic email. Check any affected open
campaigns on the vehicle page and review relay logs before assuming they
were delivered. This query identifies legacy rows for review.

```sql
SELECT n.vehicle_id, n.campaign_number, d.week_start
FROM recall_notifications n
JOIN reminder_digests d ON d.id = n.digest_id
WHERE d.sent_at IS NULL;
```

The query excludes confirmed sends and explicit baselines. Preserve the
notification history and weekly reservations. Drain senders and stop
writes before rolling back the web app and sender together. While this
sender runs, all replicas must use `b2d10be` or later so dismissals lock
the vehicle first. Disabling email alone still allows recall checks and
dismissals. Migration 014 guards archive operations during rolling updates
and is compatible with older binaries. Leave it in place while any current
sender is running.

Run migrations through 019 before deploying this version. Keep the added
columns during an application rollback to preserve plan payments. Vehicle
forms post under `/coverage/v2/` and record forms under `/coverage/` so older
replicas cannot silently discard coverage fields. If a save returns 404 during rollout, reload the form
once deployment finishes and retry. New replicas still accept earlier forms.
If a record changed to maintenance while an older warranty form was open,
reload it and check the work type and payment before saving.

`/app/carma-reminders --check-recalls` runs the recall check once for every vehicle
due one, without sending email.

NHTSA lookups are always on. The vehicle form has a "Decode VIN" button that fills
in year, make, model, and trim from NHTSA's free vPIC API, and a recall check, under
its own advisory lock, fetches NHTSA safety recalls for each active vehicle's year,
make, and model about once a week. Adding a vehicle or changing its lookup fields
also triggers a background check. Other edits skip the lookup if the last check
is still fresh. NHTSA files some recalls under trim names (such as
"E 450 4MATIC") rather than the model family a VIN decodes to (such as "E-Class"), so
the check looks up the model, the trim, their spacing variants, and NHTSA's own model
names for that make and year in the same family, and merges the campaigns by number.
The vehicle page shows open recalls and the freshness of the last check. Only a
current check can confirm "No open recalls". Open recalls also appear
in "Needs attention", and can be dismissed once fixed or not applicable. A vehicle's
first check (and the first after its year, make, or model changes) only sets a
baseline. A trim or VIN change requires a fresh lookup and preserves that
baseline. Later campaigns are eligible for the weekly digest when reminder
email is on. Both APIs are keyless; the containers only need outbound HTTPS
to `vpic.nhtsa.dot.gov` and `api.nhtsa.gov`. No configuration is needed.

Validation commands are `make test`, `make lint`, `make build`, and `make vuln`.
Both `make test` (also used in CI) and `make test-integration` run the Go race
detector; a detected race fails the test run.
The lint target runs `golangci-lint` (errcheck, staticcheck, govet, ineffassign,
gosec, bodyclose, unused, errorlint, depguard, and the gofmt formatter, configured in `.golangci.yml`) using
the project's Go toolchain. The version is pinned by `GOLANGCI_LINT_VERSION` in
the Makefile, which Renovate tracks; the first run may download the pinned tool
and its dependencies. Run `gofmt -w` on any files it reports as unformatted.
Suppress a finding only with a `//nolint:<linter> // reason` comment that says
why it is safe.
The vulnerability target runs the pinned `govulncheck@v1.6.0` with the Go version
declared by this project. The HTTP handler and repository tests need PostgreSQL:
`make test` skips them unless `CARMA_TEST_DATABASE_URL` is set, so run
`make test-integration` to start the local Compose Postgres and run the whole suite
against it, each test in its own migrated schema. CI sets the variable, and those
tests fail there if it is missing.

Local Compose mounts the PostgreSQL 19 volume at `/var/lib/postgresql`. If a
previous local database contains data you need, back it up before switching
mount layouts. Migrate or restore it into a fresh volume and keep the original
until you verify the data.

On pull requests, CI also builds the image, checks its contents, and smoke-tests it
with `scripts/smoke-image.sh IMAGE`. The script starts the container on the host
network against the CI Postgres (`CARMA_TEST_DATABASE_URL`) with development auth,
fails unless the container itself listens on port 4700 (checked with `netstat -p`
inside it, so another server on that port cannot pass for it), `/health` answers and
Docker reports the container healthy (the Dockerfile's HEALTHCHECK, run every 2 s
instead of 30 s), polling up to 30 times, a second apart, for each check, and prints
the container logs on failure. It also fails if anything is already listening on
IPv4 loopback (127.0.0.1) port 4700 before the container starts; the check does not
probe IPv6 or other addresses. The CI step has a five-minute
`timeout-minutes` as the outer bound. It needs no extra secrets. To run it locally,
point `CARMA_TEST_DATABASE_URL` at a **disposable test database** (for example the
Compose Postgres from `make test-integration`), never a database holding real data:
starting Carma runs session cleanup and background jobs against it. Without the
variable a local run skips; in CI (`CI` set) a missing variable fails the script.

The server also runs asset cleanup at startup and every seven days.
Only generated, unreferenced objects and `temporary/upload-*` files older than 48
hours are eligible. Replicas coordinate with a dedicated PostgreSQL advisory lock.
Every attempt emits `asset cleanup started` followed by exactly one of `asset cleanup
completed`, `asset cleanup skipped`, or `asset cleanup failed`. Completion/failure
events include scan, retention, pruning, failure, and reclaimed-byte counters;
partial deletion failures are reported as failed runs while preserving successful
deletion totals. For example, this LogQL query shows the latest terminal runs and
the number of files and bytes pruned (adjust the service label to match the Loki
deployment):

```logql
{service_name="proxy_carma"} | json | msg=~"asset cleanup (completed|failed|skipped)" | line_format "{{.time}} run={{.run_id}} status={{.msg}} objects={{.orphan_objects_pruned}} temporary={{.stale_temporary_files_pruned}} bytes={{.bytes_reclaimed}}"
```

In Grafana, run it newest-first with a line limit of one to confirm the latest run.

The leader jobs (asset cleanup, reminder email, the weekly digest, and the recall
check) each hold their advisory lock on a connection of their own, outside the
`DATABASE_URL` pool, for the whole run, while their queries go through the pool.
A replica that wins all four locks opens four extra connections. The digest
uses its existing lock connection to hold `KEY SHARE` only on the affected
vehicle rows during SMTP handoff. The `pgxpool_*` metrics exclude these
connections. The pool needs no slots set aside for locks.
After 30 minutes the scheduler cancels the
job context and logs `background job timed out` once the job returns.
Allow additional time for digest cleanup. Releasing vehicle row locks
can take up to two seconds. Two confirmation attempts can take five seconds
each, followed by up to five seconds to release the leader lock.

A dropped dedicated connection releases its PostgreSQL lock immediately while
its job may continue using the pool. Another replica can then start the same
job. These locks are best-effort exclusion, not an exactly-once guarantee;
notification or external-service side effects can overlap after a connection
loss. The held-lock gauge below detects current ownership but does not cancel
or fence an in-flight job. Keep the dedicated connections outside the pool to
avoid the pool-exhaustion deadlock fixed in BOB-171.

The Dockerfile's `/health` probe is process liveness. The home_swarm stack
supplies its deployment healthcheck, with `/ready` used for the initial rollout
gate before switching to `/health` (BOB-172). Dependency outages after startup
therefore do not cause container restart storms; readiness remains the probe
for dependency monitoring.

Prometheus metrics are served at `GET /metrics` on a separate internal listener,
never on the public port, so the public Traefik routers cannot expose them.
`METRICS_ADDR` sets its address (optional, default `:9464`; `off`, ignoring
case and surrounding whitespace, disables it). Configuration rejects values
that are not host:port and requires a numeric port in 0–65535; IPv6 must be
bracketed. The host itself is not validated at config load (no DNS lookup or
bind). If the address cannot be bound at runtime, including an invalid host, the
error is logged and Carma keeps serving. The default listens on all
interfaces without authentication: **never publish port 9464** in Docker/Swarm
or add a public Traefik route to it. The port is not in the Dockerfile's `EXPOSE`;
Prometheus scrapes it over the private overlay network. The listener exports:

- `http_requests_total` and `http_request_duration_seconds` by `method`, `route`
  (the chi route pattern such as `/vehicles/{vehicleID}`, or `unmatched`), and
  `code`. `/health`, `/ready`, and `/metrics` are not recorded.
- `pgxpool_*` connection pool stats: acquired, idle, total, max, and constructing
  connections, plus acquire counts and wait time.
- `carma_leader_locks_held{purpose}`: 0 or 1 for each of `asset_cleanup`,
  `reminder_email`, `reminder_digest`, and `recall_check`, based on this replica's
  dedicated backend IDs and actual `pg_locks` rows at scrape time. The query has
  a two-second deadline including pool acquisition; failed queries omit the
  series instead of reporting zero. Backend IDs are never metric labels.
- `carma_oauth_failures_total{provider,reason}`: Google callbacks with an invalid
  or expired `state`, or a failed code `exchange`.
- `carma_login_failures_total{reason}`: sign-ins refused after Google, by
  `not_invited`, `account_conflict`, or `error`.
- `carma_uploads_total{kind,result}`: `receipt` and `vehicle_photo` files stored and confirmed by the database write
  (`success`, once per new file); refused (`rejected`) because they were too large or an unsupported
  type, or were discarded with an invalid form or a refused receipt in the same
  upload; or failed (`failure`). A database error counts pending files as failed,
  including an unconfirmed commit. Such assets remain for reference-aware orphan
  cleanup; a lost database response cannot safely justify deleting them.
- `carma_jobs_total{job,result}`: background runs of `session_cleanup`,
  `asset_cleanup`, `reminder_email`, `reminder_digest`, and `recall_check`.
- The Go runtime (`go_*`) and process (`process_*`) collectors.

## Features

- **Scenic covers** use bundled artwork for matching vehicles. The automatic
  choice falls back to the saved photo, then to a forest road. Choose another
  scene or use the original photo in **Edit vehicle**. Switching scenes keeps
  the original file. Uploading a replacement photo replaces that file.
  **Make a custom scenic cover** prepares a prompt locally for use in an
  external image generator. Carma needs no image service or API key.
- **Costs → Plans** compares the extended warranty and maintenance package
  separately. In **Edit vehicle**, set each price, coverage dates and optional
  mileage limit. Enter the last covered odometer reading. Coverage ends when
  either the date or mileage limit passes. Log
  **Maintenance** for scheduled upkeep or **Repair** for a fix. Enter your
  share in **Out-of-pocket cost** ($0 if fully covered) and the covered amount
  in the plan field. Split mixed bills into two records. Each comparison
  subtracts the plan price once from payments through today within its limits.
  See [plan comparisons](docs/UI.md#plan-comparisons) for yearly totals and
  how older records are handled.

- **Home** opens the last vehicle you chose in the vehicle menu. Migration 017
  adds this preference to each account. Everyone still shares the vehicles,
  reminders and records. Use the pencil beside the mileage to log a reading.
  Editing other fields preserves newer check-ins. If someone changes the mileage
  before you save a correction, reload the vehicle and review the new reading.
- **Records** - log service/repairs with date, type, odometer, cost, vendor,
  notes, and an optional warranty end date and/or mileage; an "Under warranty
  until" badge shows while the warranty is active. Search, sort, and filter the
  history.
- **Receipts** - attach PDF/photo receipts to any record; stored on the NAS, no
  more glove-box paper.
- **Reminders** - time- and/or mileage-based intervals per vehicle and service
  type, with common starter presets offered when adding a vehicle; overdue and
  due-soon surfaced on the dashboard, with overdue email delivery.
- **Forecast** - a dashboard section listing each vehicle's services expected in
  the next 12 months. Mileage intervals are dated from the vehicle's driving rate
  over the last 12 months, and each service is costed at the average of that
  vehicle's records of the same type. Service baselines, mileage and cost
  averages all use records dated through today, so a service logged ahead of
  time counts once its date arrives. The dashboard lists up to 12 services per
  reminder, estimates the cost of every occurrence in the year (including
  several a day for a short mileage interval on a vehicle driven far enough),
  and notes when a total includes services that aren't listed. A snoozed
  reminder's next service is dated when the snooze ends, and its repeats are
  counted from there; only a snooze past the year leaves it out. Services with
  insufficient mileage history or no priced records are noted rather than
  guessed. No configuration needed.
- **Export** - filtered CSV and XLSX of any records view, including work type,
  plan payments, and shop warranty limits.

## How it will be built

Go monolith + HTMX (the dined pattern), single Docker image, Postgres on bahamut,
receipts on an NFS volume, deployed to the crystal1 Docker Swarm by the standard
GitHub Actions → Tailscale registry → bare-repo post-receive pipeline. Stack file,
Traefik route, and deploy hook will live in `home_swarm` as usual.

## Documentation

| Doc | Contents |
|---|---|
| [docs/PRD.md](docs/PRD.md) | Features, MVP vs stretch scope, data model, permissions, acceptance criteria |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Stack decisions, repo layout, storage, reminder engine, CI/CD flow |
| [docs/INFRA.md](docs/INFRA.md) | Naming, stack/Traefik/hook definitions for home_swarm, one-time bootstrap checklist |
| [docs/UI.md](docs/UI.md) | User flows, screen wireframes, HTMX interaction notes |
| [docs/mockups/](docs/mockups/) | Visual mockups of the key screens |

## Original design concepts

The original wireframes below predate the [Scenic interface](docs/UI.md#scenic).

![Garage dashboard](docs/mockups/01-garage-dashboard.png)

![Vehicle detail](docs/mockups/02-vehicle-detail.png)
