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
- 머지 전 독립 리뷰를 별도 프로세스로 실행한다: `gira run start <이슈번호> --repo StatPan/datapan-cli --role reviewer --apply --exec` 로 리뷰어 실행(구현 실행과 별도 run ID)을 띄우고 `gira run collect --id <REVIEW_RUN_ID> --repo StatPan/datapan-cli` 로 해당 실행 ID 결과를 고정 회수한다(`--latest` 사용 금지). `product-main`은 판정을 만들지 않고 전달·확인만 한다(`scripts/request-astra-review.sh`의 종료 코드 `0`은 `REQUEST_SENT` 전송 완료일 뿐 통과가 아니며 stdout·stderr에 판정 단어를 출력하지 않는다).
- 머지 실행은 `scripts/merge-with-astra-review.sh --pr <번호>` 만 사용한다. 이 스크립트는 머지 직전 `scripts/verify-astra-review.sh` 로 현재 원격 `head`·`base` SHA·`base_ref` 결속 `<!-- gira:independent-review/v1 -->` PR review receipt를 재검증한 뒤 `--match-head-commit <SHA>` 로 머지를 고정한다. 미해결 차단 사항·`CHANGES_REQUESTED`·검증 불가 시 머지하지 않는다. 상태는 `요청 전송 / 검토 중 / 결과 수신 / 수정 필요 / 검증 불가 / 승인 확인`으로 구분하고, 판정 어휘는 `확인됨` / `확인 안 됨` / `관측 불가` 셋만 사용한다.
- 독립성·판정 기준: 계정 분리는 요구하지 않는다(`allowed_recorders`는 위생 검사일 뿐 독립성 자체가 아니며, 구현과 다른 세션·프로세스 실행 ID인 `reviewer.id`·`reviewer.run_ref` ≠ `implementer.id`·`implementer.run_ref`로 분리한다). 통과(`GO`) 판정은 모든 수용 조건이 실제 관측으로 충족됐을 때만 성립한다. `acceptance_evidence`(항목별 `criterion`, `command`, `observed_output`, `status=met|충족`, `environment=real|실제|substitute|대체` 및 대체 환경 시 `scope_note`)와 `falsification`(`if_wrong_signal`, `observed`) 중 하나라도 비거나 `unmet`/`미충족`이면 `확인 안 됨`(`exit 3`)이다. 코드 소견(`code_notes`)은 별도로 기록하되 통과 판정의 근거로 쓰지 않는다.
- 정책 파일 위치: 머지 차단 지점은 `gira`의 `finish_review_policy` 하나다(GitHub 브랜치 보호·필수 상태 검사는 사용하지 않는다). base 브랜치(`main`)의 `.gira/config.yaml`에 `finish_review_policy: required_or_recorded_independent` 및 `branch_policy.mode: github-flow`를 두고, 정책 허용 목록은 base 커밋의 `config/independent-review-gate.v1.json`에서 읽는다(파일 부재·해석 불가·빈 `allowed_recorders` 시 실패 닫힘 `exit 1`). 낡은 base 정책 우회 방지는 정본 계약(`/tmp/statpan-orchestration/stale-base-gate-prevention-20261223.md`)을 따른다: `gira` 엔진의 base tip 일치가 1차 방어선이며, 저장소 스크립트는 2차 방어선으로 동작한다(런타임 `scripts/verify-astra-review.sh`는 정책 파일 비교로 좁히지 않고 `pr.base.sha != live base tip`이면 무조건 `base_sha_stale`(`exit 1`)로 실패 닫힘, CI `scripts/check-stale-base-policy.sh` 정본 복사본은 `.gira/config.yaml`과 `config/independent-review-gate.v1.json`의 Git blob OID를 직접 비교해 정책 드리프트만 차단하고 무관한 커밋은 통과시킨다).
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
