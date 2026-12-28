# tester

Scheduling, running and reporting for Go test binaries. This is DigitalOcean's
fork of [nanzhong/tester](https://github.com/nanzhong/tester), which upstream
archived in favour of [tstr](https://github.com/nanzhong/tstr).

It runs the scheduled end-to-end canaries at `e2e.digitalocean.tools`. The test
suites themselves live in [digitalocean/e2e](https://github.com/digitalocean/e2e),
whose image is built `FROM` the image published by this repository. Work on the
fork is tracked under Jira epic
[MARSOHS-1585](https://do-internal.atlassian.net/browse/MARSOHS-1585).

## Components

- **Server** (`tester serve`): holds the package configuration, schedules runs,
  serves the UI and the runner API, alerts on failures. State is in Postgres.
- **Runner** (`tester run`): claims runs from the server, executes the test
  binary, streams results back. Any number of runners can share a server.
- **Migrate** (`tester migrate`): applies pending database migrations and
  exits, for running as a pre-deploy step instead of at server startup.
- **Configuration**: one JSON file shared by server and runners.

```jsonc
{
  "packages": [
    {
      "name": "pkg",                       // test package name
      "path": "/opt/tester/bin/pkg.test",  // path to the compiled test binary
      "metric_labels": { "tier": "fast" }, // optional: extra attributes on this package's metrics
      "run_delay": 900000000000,           // optional: minimum time between scheduled runs of this package, in nanoseconds (15m here)
      "schedule": "0 9 * * *",             // optional: cron expression; replaces run_delay for this package
      "timezone": "America/Los_Angeles",   // optional: zone the schedule is read in (default UTC)
      "run_timeout": "3h",                 // optional: this package's own run timeout
      "max_resets": 1,                     // optional: this package's own reset limit
      "options": [                         // test binary flags the UI/Slack command may set
        { "name": "test.timeout", "description": "Maximum time tests can run for", "default": "1m" }
      ]
    }
  ],
  "scheduler": {
    "run_timeout": "30m",                  // a claimed run older than this with no result is reset
    "run_delay": "5m",                     // default minimum time between scheduled runs of a package
    "max_resets": 2                        // resets before a timed-out run is failed instead
  },
  "slack": {
    "default_channels": ["alerts"],
    "custom_channels": { "pkg": ["pkg-alerts"] }
  }
}
```

## Usage

```sh
go install github.com/digitalocean/tester/cmd/tester@latest
tester --help
```

Every push to `main` publishes `registry.digitalocean.com/do-e2e-canaries/tester`
with three tags via [`.github/workflows/image.yml`](.github/workflows/image.yml)
(needs the `DOCR_E2E_CANARIES_REGISTRY_DOCKERPULLJSON` repository secret, a
Docker `config.json` with push access):

- `sha-<7>`: the commit.
- `v0.<height>.0`: `height` is the first-parent commit count on `main`, so
  these order monotonically. `digitalocean/e2e` pins this tag in its
  `Dockerfile` so Dependabot can propose bumps (it cannot order `sha-*`).
- `edge`: latest `main` build.

App Platform pulls the image from DOCR in the same account.

Scheduling is driven by Postgres, not by process memory: a package is
enqueued only when it has no unfinished run and its last run was enqueued at
least `run_delay` ago, under a per-package advisory lock. Runners claim with a
single `UPDATE ... FOR UPDATE SKIP LOCKED`. Both `web` and `worker` can
therefore run with any number of replicas.

A package with a `schedule` runs at the times the cron expression names instead
of a fixed time after its last run. The expression is the standard five fields
(minute, hour, day of month, month, day of week) or a descriptor such as
`@daily`, read in `timezone` (UTC when unset; `@every` is not supported, use `run_delay`), so `0 9 * * *` in
`America/Los_Angeles` is 9 a.m. on both sides of a daylight saving change. The
same database lock keeps replicas from enqueuing a fire twice: a fire is served
once a run has been enqueued since it, and not while the package has an
unfinished run. A fire that could not run on time, because every server was down
or the previous run was still going, runs as soon as that stops being true, but
only up to an hour late (`scheduler.CronGrace`); after that it is skipped.
Settings are checked when the server starts, so a typo stops it there. Manual
runs and runs without a schedule behave as before.

A package may also set its own `run_timeout` and `max_resets`, which replace the
`scheduler` values for its runs. A long-running package can have hours without
loosening the limit for every other package.

### Server

```sh
tester serve \
  --addr 0.0.0.0:8080 \
  --base-url https://e2e.example.com \
  --api-key "$API_KEY" \
  --config /etc/tester/config.json \
  --pg-dsn "$PG_DSN" \
  --migrate-on-start=false   # default true; see Database migrations
```

Every flag can also be set as an environment variable prefixed with `SERVE_`
(`SERVE_API_KEY`, `SERVE_PG_DSN`, `SERVE_MIGRATE_ON_START`, ...).

Slack alerting and the `/tester` slash command need `--slack-access-token` and
`--slack-signing-secret`. Okta login for the UI needs `--okta-client-id`,
`--okta-client-secret`, `--okta-issuer`, `--okta-redirect-uri` and
`--okta-session-key`.

#### Database migrations

Migrations live in `db/pg_migrations.go` and are applied via
[tern](https://github.com/jackc/tern), under an advisory lock and each in its
own transaction. Every migration that runs is logged. Long-running DDL such as
index builds on large tables should be applied by hand first with
`CREATE INDEX CONCURRENTLY` (which cannot run in a transaction) and then
declared in a migration with `IF NOT EXISTS` and the same name, so the
migration is a no-op in production.

There are two ways to run them:

- **At server startup** (the default, `--migrate-on-start=true`):
  `tester serve` migrates before it listens. Simple, but
  the migration then runs inside the web container's health-check window (a
  slow one makes the deploy look unhealthy and roll back mid-migration),
  several web replicas serialize on the advisory lock, and `worker` replicas
  roll independently so they may briefly run against a not-yet-migrated
  schema.
- **As a separate step** with `tester migrate`, which applies pending
  migrations and exits 0 (non-zero on failure). Run it once per deploy before
  anything else starts, and start the server with `--migrate-on-start=false`
  (or `SERVE_MIGRATE_ON_START=false`): `tester serve` then only checks the
  schema version and refuses to start (`database schema is at version N, this
  binary expects M`) if the migrate step was skipped, rather than serving
  against a stale schema. A schema *newer* than the binary is accepted so the
  image can be rolled back.

```sh
tester migrate --pg-dsn "$PG_DSN"   # or MIGRATE_PG_DSN / SERVE_PG_DSN in the environment
```

`migrate` does not read the config file; it only needs the DSN. It falls back
to `SERVE_PG_DSN` so the job can copy the web service's environment verbatim.

On App Platform this is a `PRE_DEPLOY` job, which runs to completion before
any component of the new deployment is started. The app spec lives in
`digitalocean/e2e`, not here; the job uses the same image and DB env as `web`
(`tester` is `/bin/tester` in the image, and `serve`/`run` are invoked the
same way):

```yaml
jobs:
  - name: migrate
    kind: PRE_DEPLOY
    image:                    # same image reference as the web/worker components
      registry_type: DOCR
      registry: do-e2e-canaries
      repository: <e2e image repository>
      tag: <same tag as web/worker>
    run_command: tester migrate
    envs:
      - key: SERVE_PG_DSN     # same DB env as web; MIGRATE_PG_DSN also works
        scope: RUN_TIME
        value: ${db.DATABASE_URL}
```

Rollout order for switching an existing app over:

1. Deploy an image containing `tester migrate` with `--migrate-on-start` left
   at its default (true). Nothing changes yet.
2. Add the `PRE_DEPLOY` job to the app spec. Both the job and the server now
   migrate; the second is a no-op.
3. On the `web` component of the app spec, set `SERVE_MIGRATE_ON_START=false`
   in `envs` (or add `--migrate-on-start=false` to its `run_command`). No
   image rebuild is needed. The server now only verifies the schema.

### Runner

```sh
tester run \
  --tester-addr http://web:8080 \
  --api-key "$API_KEY" \
  --test-bins-path /bin \
  --local-test-bins-only \
  --packages-include pkg1,pkg2 \
  --packages-exclude pkg3
```

Flags can be set as `RUN_*` environment variables.

How a run's outcome is recorded:

- exit 0 or 1 with at least one test result: the run completes; per-test
  pass/fail/skip is what the tests reported (exit 1 is Go's "some tests
  failed").
- any exit status with **no** test results: the run fails, with the exit code
  and the binary's stdout/stderr as the run error. This is the `TestMain`
  bailed-out-during-setup case (missing credential, tool install or auth
  failure); it is not a test outcome and completing it would hide the cause.
- any other exit status (2 = panic/timeout, signal): the run fails with the
  exit code and output.

### Package state

A package can keep small named values that persist across its runs, for
example "the sandbox I paused in the last run". The state belongs to one
package. Tester stores each value as given and never interprets it.

All calls use the API key, like the other `/api` calls:

```sh
# Set, get, list and delete.
curl -u "x:$API_KEY" -X PUT  "$TESTER_ADDR/api/packages/soak/state/paused_at" -d '{"value":"2026-12-23T10:00:00Z"}'
curl -u "x:$API_KEY"         "$TESTER_ADDR/api/packages/soak/state/paused_at"
curl -u "x:$API_KEY"         "$TESTER_ADDR/api/packages/soak/state"
curl -u "x:$API_KEY" -X DELETE "$TESTER_ADDR/api/packages/soak/state/paused_at"
```

- A key has 1 to 255 characters: letters, digits, `.`, `_`, `:` and `-`, and it
  starts with a letter or digit.
- A value is at most 64 KiB. A larger value gets `413`.
- The package must exist in the server's package list, or the call gets `404`.
- A `PUT` replaces the value. It does not check the old value, so two runs of
  one package that write the same key at the same time can overwrite each
  other. Scheduled runs of a package do not overlap, but a manual run can
  start while another run is active.
- Retention of finished runs does not remove state.

## Metrics

Both `tester serve` and `tester run` push metrics over OTLP/HTTP. Export is
configured entirely through the standard OpenTelemetry environment variables
and is off when no endpoint is set:

```sh
OTEL_EXPORTER_OTLP_ENDPOINT=https://otlp-nyc3.digitalocean.com:443
OTEL_EXPORTER_OTLP_HEADERS="authorization=Bearer $DO_API_TOKEN"
OTEL_EXPORTER_OTLP_COMPRESSION=gzip
OTEL_SERVICE_NAME=tester            # tester-runner for workers
OTEL_METRIC_EXPORT_INTERVAL=60000   # ms, optional
```

`service.instance.id` defaults to the hostname; override with
`OTEL_RESOURCE_ATTRIBUTES=service.instance.id=...`.

| metric | kind | attributes | source |
| --- | --- | --- | --- |
| `tester.test.duration` (s) | histogram | `package`, `name`, `state` | server |
| `tester.test.last_run` (unix s) | gauge | `package`, `name`, `state` | server |
| `tester.run.queue_wait` (s) | histogram | `package` | server |
| `tester.run.duration` (s) | histogram | `package`, `result` = completed / failed | server |
| `tester.run.claims` | counter | `result` = claimed / empty / error | server |
| `tester.run.scheduled` | counter | `package` | server |
| `tester.run.reset` | counter | `package`, `result` = reset / failed | server |
| `tester.runs.pending` | gauge | `package`, `state` = queued / running | server |
| `tester.scheduler.tasks` | counter | `task` = schedule / reset / cleanup, `result` = ok / error | server |
| `tester.api.request.duration` (s) | histogram | `method`, `route`, `status` | server |
| `tester.alert.deliveries` | counter | `package`, `result` = ok / error | server |
| `tester.db.query.duration` (s) | histogram | `result` = ok / error | server |
| `tester.db.pool.connections` | gauge | `state` = used / idle | server |
| `tester.db.pool.max_connections` | gauge | | server |
| `tester.db.pool.acquires` | counter | `result` = immediate / waited / canceled | server |
| `tester.runner.polls` | counter | `result` = claimed / empty / error | runner |
| `tester.runner.run.duration` (s) | histogram | `package`, `result` = completed / failed / error | runner |

`tester.test.duration` keeps the bucket boundaries of the Prometheus
`tester_tb_run_duration_s` histogram it replaces.

### Run metadata

Every run records why it exists, alongside the runner that claims it. The
fields are stored in the run's `meta` and shown on the run page:

| field | meaning |
| --- | --- |
| `trigger` | what created the run: `schedule` (the scheduler), `slack` (the Slack command), `manual`, or any value a caller sets |
| `requested_by` | who asked for it, when someone did (the Slack user name for the Slack command) |
| `reason` | why, as free text |
| `labels` | free-form key-value pairs, for example the customer team it runs as |

Tester does not interpret any of them. `runner` is set when a runner claims the
run and cleared if the run is reset for exceeding `run_timeout`; the other
fields describe why the run exists, so they survive a reset. Runs created
before this was added read back with the new fields empty.

### Extra labels per package

A package may set `metric_labels` in the config, for example
`{"tier": "fast", "region": "ric1"}`. Those become attributes on every server
metric recorded for that package: `tester.test.*`, `tester.run.*`,
`tester.runs.pending` and `tester.alert.deliveries`. Packages without
`metric_labels` are unchanged. Names are free-form and tester does not
interpret them, but they must be valid label names and cannot be one of the
attributes tester sets itself (`package`, `name`, `state`, `result`, `task`,
`method`, `route`, `status`). `tester serve` refuses to start otherwise.

The runner's own metrics (`tester.runner.*`) do not get them: the runner does
not read the server config. Join on `package` if you need them there.

What the less obvious ones mean:

- `tester.run.duration{result="failed"}` counts every run that ended failed:
  the ones a runner reported, and the ones the scheduler failed for exceeding
  `run_timeout` on every attempt (those are also in
  `tester.run.reset{result="failed"}`, and their duration is the time since
  the last claim). A run that is only reset has not finished and is not here.
- `tester.runner.run.duration`'s `result` is the outcome the server accepted,
  so it agrees with `tester.run.duration` for the same run. `error` means the
  runner could not finish the run or could not report it.
- `tester.scheduler.tasks` at a steady rate is the scheduler heartbeat;
  `result="error"` means that task could not reach the database.
- `tester.alert.deliveries` is counted once per configured alerter per failed
  test. `result="error"` is an alert nobody received.
- `tester.api.request.duration`'s `route` is the route template
  (`/api/runs/{run_id}/complete`). Requests that match no route are not
  recorded. Its count is the request count.

### Querying

The observability edge is expected to store these series under the names they
are sent with, as it does for other OTLP-fed series: dotted, with no unit or
`_total` suffix (`tester.test.duration_bucket`, `tester.run.claims`), and
with resource attributes as dotted labels (`service.name`,
`service.instance.id`) rather than `job` and `instance`. Select by name with
`{__name__="tester.test.last_run"}`. This is not confirmed for tester until
the first production push; check the stored names then, before a rule or
panel depends on one.

Every process exports its own series, told apart by `service.instance.id`.

- Counters and histograms are per process and add up: use `sum`.
- `tester.runs.pending` is read from the shared database, so every `serve`
  replica reports the same number. Use `max by (package, state)`. `sum`
  multiplies the queue depth by the replica count.
- `tester.test.last_run` is recorded only by the replica that received the
  result. Use `max by (name, state)` to get the most recent one.

### `/metrics`

`tester serve` still serves the two original Prometheus series on `/metrics`
(`tester_tb_run_duration_s` and `testr_tb_run_last_timestamp`), because
Pandora scrapes `e2e.digitalocean.tools/metrics` for dashboards and alert
rules that have not moved to the pushed series yet. It only works at all
because a scrape of whichever replica answers is good enough for those two
series; nothing new should be built on it, and it goes once its readers have
moved.

## Development

```sh
make dev/up        # postgres:16 in docker on 127.0.0.1:5432
make dev/test      # go test ./... with PG_DSN pointed at it
make dev/down
make generate      # regenerate db/db_mock.go after changing db.DB
```

`db` tests are skipped when `PG_DSN` is unset.
