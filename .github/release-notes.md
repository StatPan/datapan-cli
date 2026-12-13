## Changes since v0.1.40

This is release preparation only; no release has been published by this change.

### CLI and Registry

- Execute bounded, immutable Registry observation plans and validate their release bundles and runtime closure (#185). Support source-evidenced read-only SOAP plans (#187).
- Increase bounded Health catalog capacity (#183) and accept bounded complete operation-plan evidence manifests and partial-provider identities (#189).
- Bind observation-only response profiles and optional SOAP discriminators to their policies (#191, #193); select Health operation plans by exact source (#195).
- Preserve the selected operation binding in verification reports (#208).
- Bound the local BYOK response export journey (#203); add an offline end-to-end BYOK journey test (#201).

### Documentation and release checks

- Add installation and quickstart guides (#202), and update repository agent operating instructions (#198, #200).
- Request the Windows `dp` alias in release smoke tests (#206).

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
