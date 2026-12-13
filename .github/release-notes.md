## v0.1.47 — Changes since v0.1.46

Datapan CLI binary archives and checksums are attached to this release. Install
the archive for your platform, then put `datapan` (or the optional `dp` alias)
on `PATH`.

### Registry rotation verification (#233)

In opt-in rotation mode, `datapan catalog verify` checks the exact bytes of
`batch-plan.json`, including the final newline, against the SHA-256 supplied
independently by the trusted runner in `DATAPAN_ROTATION_BATCH_SHA256`.
This check does not change the rotation plan or receipt wire format. The
receipt remains separate from the strict `datapan.verification.v1` report.

A missing or mismatched plan, batch digest, or run context blocks dispatch
instead of falling back to ordinary verification. The CLI skips operations
with unproven requiredness or approval, unsafe transport, or a final query
that differs from the plan. Skipped requests have no `used_params_digest`;
dispatched requests retain it even on failure. An entirely skipped rotation
returns a nonzero exit status.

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
