## Changes since v0.1.40

Datapan CLI binary archives and checksums are attached to this release. Install
the archive for your platform, then put `datapan` (or the optional `dp` alias)
on `PATH`.

### CLI and Registry

- Execute bounded, immutable Registry observation plans and validate their release bundles and runtime closure (#185). Support source-evidenced read-only SOAP plans (#187).
- Increase bounded Health catalog capacity (#183) and accept bounded complete operation-plan evidence manifests and partial-provider identities (#189).
- Bind observation-only response profiles and optional SOAP discriminators to their policies (#191, #193); select Health operation plans by exact source (#195).
- Preserve optional `identity_key` and `contract_binding` fields when filtering or merging verification reports (#208). The binding records the Registry operation contract and its producer run and plan; legacy rows without these fields remain supported.
- Bound the local BYOK response export journey (#203); add an offline end-to-end BYOK journey test (#201).

### Build and dependency security

The planned release build uses Go 1.26.12 and updates `golang.org/x/net` to
v0.55.0, `golang.org/x/sys` to v0.45.0, and `golang.org/x/text` to v0.41.0.
Before packaging, both binaries are checked for at least Go 1.26.10 and
`golang.org/x/text` v0.41.0. These changes depend on a separate pending change.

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
