# Agent Instructions

## Purpose and source of truth (Datapan Core)

**Core objective** (statpan_docs `projects/datapan/STRATEGY_CONTROL.md`):
공공데이터 전반을 파악하고, 필요한 데이터를 지속적으로 확보·갱신·검증하여 여러 사업에서 재사용할 수 있게 유지·공급한다.
This repo is one part of the Datapan Core product (Registry, Data, CLI, Health, Web, Infra). The product is a maintainable public-data foundation, not a single business model, procurement product, or sample cohort.

**Read order for agents** (private repo `StatPan/statpan_docs`, read `origin/main`, not a stale local checkout; reviewed at `578aebc`, 2026-10-17):
1. `projects/datapan/README.md` — source precedence.
2. `projects/datapan/REPO_CONTRACTS.md` — this repo's goal and standing feature IDs (see "Repository development goals" and its own section).
3. `projects/datapan/PM_DECISION_POLICY.md` — how requirements become Goals/issues; acceptance and escalation.
4. `projects/datapan/core/OPERATING_MODEL.md` — production vs delivery, reuse/isolation, cost, CTR/NFR/FLEX requirements.
Precedence: accepted strategy > REPO_CONTRACTS > OPERATING_MODEL > business/ research (hypotheses, not decisions) > historical docs. Implementation truth is default-branch code/tests; operational claims need dated runtime evidence; execution state lives in GitHub Goals/issues/PRs.

**Principles that bind every change**
- Production, publication, delivery, consumer receipt and customer acceptance are separate facts. Never report one as another.
- Failed/partial/unknown/not-measured are distinct states; unmeasured cost or coverage is not zero or complete. A failed refresh must not overwrite the last good version.
- Identity, provenance, observation time, and rights stay explicit. Name similarity or model inference alone is not a fact.
- Open/DIY local use stays genuinely useful; do not weaken it to push paid use. Paid value = recurring responsibility (collect, validate, refresh, source-change response, history/recovery, delivery).
- Customer-private/specific work is isolated from shared Core; reuse needs named evidence, rights, and bounded maintenance cost.
- Do not adopt a business model, price, offer, or market from an engineering ticket. Business research is not a decision; a Core release does not prove demand.
- Opening an issue/PR does not mean it is approved or prioritized. Deployment, publication, commercial activation, secrets, and ownership changes need their own explicit approval.
- Record gaps honestly: when code, docs, or runtime disagree, open/refresh an issue rather than silently changing one side.

### CLI purpose and completion boundary

The authoritative CLI contract is `statpan_docs` `projects/datapan/REPO_CONTRACTS.md`, read directly with `git -C /home/statpan/workspace/statpan_docs show origin/main:projects/datapan/REPO_CONTRACTS.md`; that checkout is read-only because its local state is stale and dirty. The CLI is the local execution and consumer-compatibility surface: CLI-01 installs and validates pinned Registry content, CLI-02 provides local discovery and access guidance, CLI-03 executes supported provider calls with user-owned credentials, CLI-04 inspects/caches/exports local results and generates integrations, and CLI-05 provides doctor, verification, and deterministic machine-readable contracts. The repository is complete when supported environments establish install → search → access guidance → call/file path → verification/export, while incompatible contracts, permissions, provider failures, and legitimate empty results remain explicit rather than appearing successful.

These local capabilities must complete without a mandatory Datapan-hosted service: hosted access is optional for the promised local workflows, credentials remain user-controlled, and local artifacts are not automatically published datasets. The CLI consumes Registry contracts but does not own canonical Registry publication, Data's dataset production, or hosted credential custody.

## Purpose
This repository delivers a local CLI for install → search → access guidance → call → export.

## Commands
- `go test ./...` — run the full Go test suite.
- `go vet ./...` — run static checks.
- `go build ./cmd/datapan ./cmd/dp` — build both commands.
- `go run ./cmd/datapan search "아파트" --json` — exercise local search.
- CI runs tests, vet, governance checks, installer checks, and both builds; pull-request checks run on Linux only, pre-release macOS real-device verification is tracked in [#261](https://github.com/StatPan/datapan-cli/issues/261), and push, schedule, manual-dispatch, and release runs remain multi-OS.
- Required CI gates pass only on actual success: cancelled dependencies stay nonzero, and only exact same-run/attempt/head jobs plus check annotations (`runner_id=0`, empty `runner_name`, `steps=[]`, `cancelled`, exact hosted-runner failure annotation) yield a separate nonzero infrastructure verdict—attempt 1 gives one operator full-recheck notice, later recurrence reports to PM; failure, manual, unknown, or lookup-error cases block without recheck guidance ([#260](https://github.com/StatPan/datapan-cli/issues/260)).

## Delegation and safety
- One issue and one branch per change; state scope and acceptance criteria before delegation.

### Independent review
- Run the reviewer as a separate process/run from the implementer:
  - `gira run start <issue> --repo StatPan/datapan-cli --role reviewer --apply --exec`
  - `gira run collect --id <REVIEW_RUN_ID> --repo StatPan/datapan-cli` (never `--latest`)
- Create the PR review receipt only with `gira run receipt --id <REVIEW_RUN_ID> --ticket <issue> --repo StatPan/datapan-cli --implementer-id <ID> --implementer-run-ref <REF> --evidence-ref <structured evidence comment URL> --apply` (dry-run `--dry-run`).
- `scripts/request-astra-review.sh` exit `0` means only `REQUEST_SENT`; it is not a verdict, prints no verdict words, and `--help`/`-h` is usage exit `2`.

### Merge gate
- Use only `scripts/merge-with-astra-review.sh --pr <PR>`; it has no direct `gh pr merge`.
- Before merge it re-runs `scripts/verify-astra-review.sh` against live remote `head`/`base` SHA/`base_ref`, resolves exactly one same-repo linked ticket via `gh pr view --json closingIssuesReferences`, and delegates with `--expect-head <FULL_SHA> --apply` (dry-run `--dry-run`) to `gira ticket finish <ticket> --repo <OWNER/REPO>`.
- Do not merge on unresolved blockers, `CHANGES_REQUESTED`, unavailable verification, or missing/ambiguous/foreign-repo linked tickets. Use only verdict words `확인됨` / `확인 안 됨` / `관측 불가`.

### Receipt and behavioral evidence
- Independence requires distinct reviewer/implementer IDs and run refs (`reviewer.id`/`reviewer.run_ref` != `implementer.id`/`implementer.run_ref`); account separation is not required, and `allowed_recorders` is a hygiene check.
- Receipts use only standard Gira fields (`schema_version`, `repository`, `pull_request`, `head_sha`, `base_ref`, `base_sha`, `verdict`, `reviewer`, `implementer`, `recorder`, `independent`, `evidence_refs`, `findings`, `supersedes_review_ids`, `limitations`). Never put `acceptance_evidence`, `falsification`, or `code_notes` in the receipt (Gira rejects unknown fields).
- Put behavioral evidence in a PR comment by the trusted recorder containing `<!-- gira:independent-review-evidence/v1 -->` plus JSON (`schema_version=gira-independent-review-evidence/v1`, `repository`, `pull_request`, `head_sha`, `base_sha`, `base_ref`, `acceptance_evidence`, `falsification`, optional `code_notes`), and include its `#issuecomment-<ID>` URL in `evidence_refs`. Also accept the exact `gira ticket note --kind check --target pr` prefix (`## Check` + blank line, optional `Context:` trailer).
- `scripts/verify-astra-review.sh` fetches the referenced remote PR comments and checks author == `recorder`, target repo/PR, and head/base/ref binding. GO requires complete observed `acceptance_evidence` (`status` met/충족, real/실제 or substitute/대체 with `scope_note`) and `falsification`; otherwise exit `3`. `evidence_refs` may also contain ordinary PR comment/PR URLs, but exactly one structured evidence comment is required. `code_notes` is never pass evidence.

### Policy sources and failure reasons
- Merge blocking is Gira `finish_review_policy` only (no GitHub branch protection/required checks). Base `main` `.gira/config.yaml` sets `finish_review_policy: required_or_recorded_independent` and `branch_policy.mode: github-flow`; allowed list comes from base commit `config/independent-review-gate.v1.json`. The CLI verifier supports only `required_or_recorded_independent`; `none`/`required` fail closed as unsupported by this repository gate (repo scope, not a claim that Gira blocked the mode).
- Contract: `StatPan/gira` repository `docs/finish-review-policy.md`. Gira base-tip equality is the first defense (official blocker `review_policy_stale_base`); `scripts/verify-astra-review.sh` also fails closed on `pr.base.sha != live base tip` with `reason=review_policy_stale_base` (auxiliary detail `base_sha_stale`, exit `1`). CI `scripts/check-stale-base-policy.sh` is the separate repo copy check: base `.gira/config.yaml` and gate JSON Git blob OIDs must be unchanged; unrelated commits pass. A second CI check, `scripts/check-review-base-binding.sh`, separately requires the PR base SHA to equal the live base tip and to be an ancestor of the PR head, failing closed on missing refs/commits. PR CI `Review gate verify` extracts `scripts/verify-astra-review.sh` from the PR base commit (never the PR-controlled checkout) and runs it with read-only `GH_TOKEN` in the environment, explicit `--repo`, `--pr`, and event `--head`; its exit code propagates into `CI Gate`. Receipt submission after a failed run requires rerunning the failed job on the same head, not pushing a new head.
- Distinguish policy failures from observation failures: missing base `.gira/config.yaml` or top-level policy key -> `review_policy_not_configured`; invalid/duplicate/nested config or policy, or recorded mode missing/invalid gate JSON -> `review_policy_invalid`; GitHub API failure -> `review_evidence_unavailable` / `관측 불가` (never reclassified as a policy error).
- Never perform live calls without permission; use offline mocks for provider work.
- Never rotate secrets, expose credentials, publish releases, create release tags, or make destructive infrastructure changes.
- CLI release publication is an operator-approved step.
- Protect `.datapan/` user data, including browser profiles; do not inspect, edit, or delete it.
- Follow the workspace rules in `/home/statpan/workspace/AGENTS.md`.

## Evidence
Record every material decision as `[command / exit code / actual output / interpretation / unknown]`.
Do not abbreviate hashes. Include reproducible command output in the PR.

## Milestones
Milestone and execution status are maintained in GitHub issues and PRs; verify with `gh issue list --repo StatPan/datapan-cli --state open` rather than treating this document as a live tracker. At the time of this update, #196 tracks the v1 bounded local BYOK call/inspect/provenance-preserving export outcome, while blocked #173 and #165 track the Beta three-OS Registry consumer proof and rollback receipts.
