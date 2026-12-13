## Changes since v0.1.41

Datapan CLI binary archives and checksums are attached to this release. Install
the archive for your platform, then put `datapan` (or the optional `dp` alias)
on `PATH`.

### Build and dependency security

- Update `golang.org/x/net` to v0.62.0, `golang.org/x/sys` to v0.49.0, and `golang.org/x/text` to v0.43.0 (#215).
- Check both release binaries for Go 1.26.10 or later, `golang.org/x/text` v0.41.0 or later, and `golang.org/x/net` v0.62.0 or later before packaging (#215).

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
