## Changes since v0.1.44

Datapan CLI binary archives and checksums are attached to this release. Install
the archive for your platform, then put `datapan` (or the optional `dp` alias)
on `PATH`.

### Catalog verification

`catalog verify` defaults to serialized physical attempts per host, at least one
second apart, including retries. It does not follow redirects. It stops per host
on the first HTTP 429 without retry, or on data.go.kr gateway body quota signals
(code 22, 23, 429, or quota wording), regardless of other signals. It records a
valid `Retry-After` when present and reports counts, spacing, and the stop reason.
In the absence of a quota signal, duplicate, mixed, conflicting, null, or malformed gateway status signals never verify and are reported as `ambiguous_result_code`. (#224)

### Provider result codes

For operations with a declared response assertion, `catalog verify` evaluates provider result codes against the digest-bound, typed, reviewed Registry v2 contract. No new global aliases are introduced, and observation-only assertions cannot establish success. (#223)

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
