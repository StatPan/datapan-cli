## Changes since v0.1.42

Datapan CLI binary archives and checksums are attached to this release. Install
the archive for your platform, then put `datapan` (or the optional `dp` alias)
on `PATH`.

### Static Health observation

`datapan health observe --plan PATH --plan-sha256 SHA --shard-index N`
selects one of eight pinned plan members per invocation (#216). It checks all
reviewed memberships and reads the service key only from the
`DATAPAN_DATA_GO_KR_SERVICE_KEY` environment variable. This does not add
operations from the general observation inventory.

Health callers must serialize requests and start them at least one second apart.
Success requires HTTP 200 and positive provider status without conflicting
indicators; HTTP transport success alone is not verification. On success, stdout
contains only a redacted `datapan.health-static-observation.v1` JSON object with
seven fields: `schema_version`, `plan_sha256`, `shard_index`,
`membership_digest`, `request_started`, `response_observed`, and
`terminal_state`. On failure, stdout is empty and the diagnostic is redacted.

## Health probe receipt contract

The CLI supports the one-operation `datapan.health-probe.v1` receipt:

```text
datapan verify --ref REF --operation NAME --health --output receipt.json --json
```

The receipt binds a redacted operation observation to the installed immutable
Registry revision and digests. It never contains credentials, full query URLs,
response bodies, or response rows.

An operation observation is not a provider SLA, a guarantee that every API at
the provider is available, or a data-freshness assertion. Empty data remains an
observation; schema and freshness stay `not_observed` unless a Registry policy
explicitly supports them.

Healthcheck may invoke this local CLI contract with its own operational
credential boundary. Scheduling, credential storage, retries, history, alerts,
and status UI are not part of Datapan CLI.
