#!/usr/bin/env bash
set -euo pipefail

# Regression for the fail-closed CI preconditions in .github/workflows/ci.yml
# that run directly before the shared scripts/check-stale-base-policy.sh guard
# in both the "changes" and "review-gate-base" jobs.
# Both workflow step bodies are extracted from the YAML and executed unchanged
# against Git fixtures with a local bare origin whose main points at the fixture
# live commit. All fixtures, logs, and retained objects stay under scratch.
#
# Usage:
#   bash scripts/check-stale-base-policy-ci-precondition-test.sh [scratch-dir]

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SCRATCH_PARENT="${1:-${F4_SCRATCH_ROOT:-}}"
if [ -n "$SCRATCH_PARENT" ]; then
  mkdir -p "$SCRATCH_PARENT"
  SCRATCH_PARENT="$(cd "$SCRATCH_PARENT" && pwd)"
  WORK="$(mktemp -d "$SCRATCH_PARENT/ci-stale-policy-precondition.XXXXXX")"
else
  WORK="$(mktemp -d "${TMPDIR:-/tmp}/ci-stale-policy-precondition.XXXXXX")"
fi
printf 'SCRATCH=%s\n' "$WORK"

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY \
  GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR || true

PASS=0
FAIL=0
record_pass() {
  PASS=$((PASS + 1))
  printf 'PASS: %s\n' "$1"
}
record_fail() {
  FAIL=$((FAIL + 1))
  printf 'FAIL: %s\n' "$1"
}

WORKFLOW="$ROOT/.github/workflows/ci.yml"
STEP_CHANGES="$WORK/ci-stale-policy-step-changes.sh"
STEP_REVIEW_GATE_BASE="$WORK/ci-stale-policy-step-review-gate-base.sh"

extract_step() {
  local out="$1"
  local nth="$2"
  awk -v nth="$nth" '
    $0 ~ /^      - name: Check stale base review policy drift[[:space:]]*$/ {
      count++
      if (count == nth) { found=1; next }
    }
    found && $0 ~ /^        run: [|][[:space:]]*$/ { in_run=1; next }
    in_run {
      if ($0 ~ /^          /) { print substr($0, 11); next }
      if ($0 ~ /^[[:space:]]*$/) { print ""; next }
      exit
    }
  ' "$WORKFLOW" > "$out"
}

STEP_MATCH_COUNT="$(grep -c '^      - name: Check stale base review policy drift[[:space:]]*$' "$WORKFLOW" || true)"
if [ "$STEP_MATCH_COUNT" -ne 2 ]; then
  printf 'error: expected 2 stale-policy CI steps in %s, found %s\n' \
    "$WORKFLOW" "$STEP_MATCH_COUNT" >&2
  exit 1
fi
extract_step "$STEP_CHANGES" 1
extract_step "$STEP_REVIEW_GATE_BASE" 2

validate_step() {
  local label="$1"
  local step="$2"
  local caller_marker="$3"
  if [ ! -s "$step" ]; then
    printf 'error: failed to extract stale-policy CI step for %s from %s\n' \
      "$label" "$WORKFLOW" >&2
    exit 1
  fi
  local needle
  for needle in \
    'git cat-file tree "${sha}^{tree}"' \
    'git cat-file blob "${sha}:${path}"' \
    'error: commit tree unavailable or unreadable: ${sha}' \
    'error: mandatory policy file absent or unreadable: ${sha}:${path}' \
    '[[ "$sha" =~ ^[0-9a-fA-F]{40}$ ]]' \
    '.gira/config.yaml' \
    'config/independent-review-gate.v1.json' \
    'bash scripts/check-stale-base-policy.sh --base-sha "$BASE_SHA" --live-base-sha "$LIVE_BASE_SHA"'; do
    if ! grep -Fq -- "$needle" "$step"; then
      printf 'error: extracted %s step missing required precondition fragment: %s\n' \
        "$label" "$needle" >&2
      exit 1
    fi
  done
  if ! grep -Fq -- "$caller_marker" "$step"; then
    printf 'error: extracted %s step missing caller marker: %s\n' \
      "$label" "$caller_marker" >&2
    exit 1
  fi
}
validate_step "changes" "$STEP_CHANGES" 'git fetch --no-tags origin "${BASE_REF}"'
validate_step "review-gate-base" "$STEP_REVIEW_GATE_BASE" \
  'LIVE_BASE_SHA="$(git rev-parse --verify "refs/remotes/origin/${BASE_REF}^{commit}")"'

new_repo() {
  local repo="$1"
  mkdir -p "$repo/.gira" "$repo/config" "$repo/scripts"
  git -C "$repo" init -q -b main
  git -C "$repo" config user.email "test@example.com"
  git -C "$repo" config user.name "Test"
  git -C "$repo" config gc.auto 0
  cp "$ROOT/scripts/check-stale-base-policy.sh" "$repo/scripts/check-stale-base-policy.sh"
  printf 'base\n' > "$repo/README.md"
  printf '%s\n' \
    'repo: StatPan/datapan-cli' \
    'finish_review_policy: required_or_recorded_independent' \
    'branch_policy:' \
    '  mode: github-flow' \
    > "$repo/.gira/config.yaml"
  printf '%s\n' \
    '{"schema_version":"independent-review-gate/v1"}' \
    > "$repo/config/independent-review-gate.v1.json"
  git -C "$repo" add README.md .gira/config.yaml \
    config/independent-review-gate.v1.json scripts/check-stale-base-policy.sh
  git -C "$repo" commit -qm "base"
}

publish_origin_main() {
  local repo="$1"
  local origin="$2"
  local live_sha="$3"
  git init -q --bare "$origin"
  git -C "$origin" config gc.auto 0
  git -C "$origin" symbolic-ref HEAD refs/heads/main
  git -C "$repo" remote add origin "$origin"
  git -C "$repo" push -q origin "${live_sha}:refs/heads/main"
  git -C "$repo" fetch -q --no-tags origin main
  if [ "$(git -C "$repo" rev-parse "refs/remotes/origin/main")" != "$live_sha" ]; then
    printf 'error: fixture origin/main did not resolve to %s\n' "$live_sha" >&2
    exit 1
  fi
}

retain_loose_object() {
  local repo="$1"
  local oid="$2"
  local dest_dir="$3"
  local object_path="$repo/.git/objects/${oid:0:2}/${oid:2}"
  mkdir -p "$dest_dir"
  if [ ! -f "$object_path" ]; then
    printf 'error: expected loose object at %s\n' "$object_path" >&2
    exit 1
  fi
  mv "$object_path" "$dest_dir/$oid"
  printf 'retained object %s from %s\n' "$oid" "$object_path"
}

assert_object_still_absent() {
  local label="$1"
  local object_path="$2"
  if [ -e "$object_path" ]; then
    record_fail "$label: object unexpectedly restored at $object_path"
  else
    record_pass "$label: object remained absent/unreadable after both callers"
  fi
}

run_step_case() {
  local name="$1"
  local caller="$2"
  local step="$3"
  local repo="$4"
  local base_sha="$5"
  local expected_rc="$6"
  local expected_stdout="$7"
  local expected_stderr_substring="${8:-}"
  local case_dir="$WORK/$name"
  mkdir -p "$case_dir"
  local tag="${name}.${caller}"
  local stdout_log="$case_dir/${caller}.stdout.log"
  local stderr_log="$case_dir/${caller}.stderr.log"
  local rc
  if (cd "$repo" && BASE_SHA="$base_sha" BASE_REF="main" bash "$step") \
    >"$stdout_log" 2>"$stderr_log"; then
    rc=0
  else
    rc=$?
  fi
  local actual_stdout actual_stderr
  actual_stdout="$(cat "$stdout_log")"
  actual_stderr="$(cat "$stderr_log")"
  printf '%s: exit=%s stdout=%q stderr=%q\n' \
    "$tag" "$rc" "$actual_stdout" "$actual_stderr"
  if [ "$rc" -eq "$expected_rc" ]; then
    record_pass "$tag: exit $rc"
  else
    record_fail "$tag: expected exit $expected_rc, got $rc"
  fi
  if [ "$actual_stdout" = "$expected_stdout" ]; then
    record_pass "$tag: stdout matched"
  else
    record_fail "$tag: stdout expected [$expected_stdout], got [$actual_stdout]"
  fi
  if [ "$expected_rc" -ne 0 ]; then
    case "$actual_stdout" in
      *BASE_POLICY_CURRENT*)
        record_fail "$tag: stdout must not contain BASE_POLICY_CURRENT"
        ;;
      *)
        record_pass "$tag: stdout omitted BASE_POLICY_CURRENT"
        ;;
    esac
  fi
  if [ -n "$expected_stderr_substring" ]; then
    case "$actual_stderr" in
      *"$expected_stderr_substring"*)
        record_pass "$tag: stderr contained expected diagnostic"
        ;;
      *)
        record_fail "$tag: stderr missing [$expected_stderr_substring]"
        ;;
    esac
  fi
}

run_case() {
  local name="$1"
  local repo="$2"
  local base_sha="$3"
  local expected_rc="$4"
  local expected_stdout="$5"
  local expected_stderr_substring="${6:-}"
  run_step_case "$name" "changes" "$STEP_CHANGES" "$repo" \
    "$base_sha" "$expected_rc" "$expected_stdout" "$expected_stderr_substring"
  run_step_case "$name" "review_gate_base" "$STEP_REVIEW_GATE_BASE" "$repo" \
    "$base_sha" "$expected_rc" "$expected_stdout" "$expected_stderr_substring"
}

REPO_CURRENT_SAME="$WORK/current-same"
new_repo "$REPO_CURRENT_SAME"
CURRENT_SAME_SHA="$(git -C "$REPO_CURRENT_SAME" rev-parse HEAD)"
publish_origin_main "$REPO_CURRENT_SAME" "$WORK/current-same-origin.git" \
  "$CURRENT_SAME_SHA"
run_case "current_same_commit" "$REPO_CURRENT_SAME" "$CURRENT_SAME_SHA" \
  0 "BASE_POLICY_CURRENT"

REPO_CURRENT_NONPOLICY="$WORK/current-nonpolicy"
new_repo "$REPO_CURRENT_NONPOLICY"
BASE_NONPOLICY_SHA="$(git -C "$REPO_CURRENT_NONPOLICY" rev-parse HEAD)"
printf 'docs update\n' >> "$REPO_CURRENT_NONPOLICY/README.md"
git -C "$REPO_CURRENT_NONPOLICY" add README.md
git -C "$REPO_CURRENT_NONPOLICY" commit -qm "non-policy change"
LIVE_NONPOLICY_SHA="$(git -C "$REPO_CURRENT_NONPOLICY" rev-parse HEAD)"
publish_origin_main "$REPO_CURRENT_NONPOLICY" "$WORK/current-nonpolicy-origin.git" \
  "$LIVE_NONPOLICY_SHA"
run_case "current_nonpolicy_commit" "$REPO_CURRENT_NONPOLICY" "$BASE_NONPOLICY_SHA" \
  0 "BASE_POLICY_CURRENT"

REPO_DRIFT="$WORK/drift"
new_repo "$REPO_DRIFT"
BASE_DRIFT_SHA="$(git -C "$REPO_DRIFT" rev-parse HEAD)"
printf '%s\n' \
  '{"schema_version":"independent-review-gate/v1","allowed_recorders":["other"]}' \
  > "$REPO_DRIFT/config/independent-review-gate.v1.json"
git -C "$REPO_DRIFT" add config/independent-review-gate.v1.json
git -C "$REPO_DRIFT" commit -qm "change policy gate"
LIVE_DRIFT_SHA="$(git -C "$REPO_DRIFT" rev-parse HEAD)"
publish_origin_main "$REPO_DRIFT" "$WORK/drift-origin.git" "$LIVE_DRIFT_SHA"
run_case "drift_policy_gate" "$REPO_DRIFT" "$BASE_DRIFT_SHA" \
  1 "STALE_BASE_POLICY_DRIFT changed=config/independent-review-gate.v1.json"

REPO_MISSING_TREE_BASE="$WORK/missing-tree-base"
new_repo "$REPO_MISSING_TREE_BASE"
BASE_MISSING_TREE_BASE_SHA="$(git -C "$REPO_MISSING_TREE_BASE" rev-parse HEAD)"
printf 'docs update\n' >> "$REPO_MISSING_TREE_BASE/README.md"
git -C "$REPO_MISSING_TREE_BASE" add README.md
git -C "$REPO_MISSING_TREE_BASE" commit -qm "non-policy change for missing base tree"
LIVE_MISSING_TREE_BASE_SHA="$(git -C "$REPO_MISSING_TREE_BASE" rev-parse HEAD)"
publish_origin_main "$REPO_MISSING_TREE_BASE" \
  "$WORK/missing-tree-base-origin.git" "$LIVE_MISSING_TREE_BASE_SHA"
TREE_MISSING_BASE_OID="$(git -C "$REPO_MISSING_TREE_BASE" rev-parse "${BASE_MISSING_TREE_BASE_SHA}^{tree}")"
TREE_MISSING_BASE_PATH="$REPO_MISSING_TREE_BASE/.git/objects/${TREE_MISSING_BASE_OID:0:2}/${TREE_MISSING_BASE_OID:2}"
retain_loose_object "$REPO_MISSING_TREE_BASE" "$TREE_MISSING_BASE_OID" \
  "$WORK/retained/missing-tree-base"
run_case "missing_tree_base" "$REPO_MISSING_TREE_BASE" \
  "$BASE_MISSING_TREE_BASE_SHA" 1 "" \
  "error: commit tree unavailable or unreadable: ${BASE_MISSING_TREE_BASE_SHA}"
assert_object_still_absent "missing_tree_base" "$TREE_MISSING_BASE_PATH"

REPO_MISSING_TREE_LIVE="$WORK/missing-tree-live"
new_repo "$REPO_MISSING_TREE_LIVE"
BASE_MISSING_TREE_LIVE_SHA="$(git -C "$REPO_MISSING_TREE_LIVE" rev-parse HEAD)"
printf 'docs update\n' >> "$REPO_MISSING_TREE_LIVE/README.md"
git -C "$REPO_MISSING_TREE_LIVE" add README.md
git -C "$REPO_MISSING_TREE_LIVE" commit -qm "non-policy change for missing live tree"
LIVE_MISSING_TREE_LIVE_SHA="$(git -C "$REPO_MISSING_TREE_LIVE" rev-parse HEAD)"
publish_origin_main "$REPO_MISSING_TREE_LIVE" \
  "$WORK/missing-tree-live-origin.git" "$LIVE_MISSING_TREE_LIVE_SHA"
TREE_MISSING_LIVE_OID="$(git -C "$REPO_MISSING_TREE_LIVE" rev-parse "${LIVE_MISSING_TREE_LIVE_SHA}^{tree}")"
TREE_MISSING_LIVE_PATH="$REPO_MISSING_TREE_LIVE/.git/objects/${TREE_MISSING_LIVE_OID:0:2}/${TREE_MISSING_LIVE_OID:2}"
retain_loose_object "$REPO_MISSING_TREE_LIVE" "$TREE_MISSING_LIVE_OID" \
  "$WORK/retained/missing-tree-live"
run_case "missing_tree_live" "$REPO_MISSING_TREE_LIVE" \
  "$BASE_MISSING_TREE_LIVE_SHA" 1 "" \
  "error: commit tree unavailable or unreadable: ${LIVE_MISSING_TREE_LIVE_SHA}"
assert_object_still_absent "missing_tree_live" "$TREE_MISSING_LIVE_PATH"

REPO_ABSENT_POLICY_LIVE="$WORK/absent-policy-live"
new_repo "$REPO_ABSENT_POLICY_LIVE"
BASE_ABSENT_POLICY_LIVE_SHA="$(git -C "$REPO_ABSENT_POLICY_LIVE" rev-parse HEAD)"
git -C "$REPO_ABSENT_POLICY_LIVE" rm -q config/independent-review-gate.v1.json
git -C "$REPO_ABSENT_POLICY_LIVE" commit -qm "remove mandatory policy file"
LIVE_ABSENT_POLICY_LIVE_SHA="$(git -C "$REPO_ABSENT_POLICY_LIVE" rev-parse HEAD)"
publish_origin_main "$REPO_ABSENT_POLICY_LIVE" \
  "$WORK/absent-policy-live-origin.git" "$LIVE_ABSENT_POLICY_LIVE_SHA"
run_case "absent_mandatory_policy_file_live" "$REPO_ABSENT_POLICY_LIVE" \
  "$BASE_ABSENT_POLICY_LIVE_SHA" 1 "" \
  "error: mandatory policy file absent or unreadable: ${LIVE_ABSENT_POLICY_LIVE_SHA}:config/independent-review-gate.v1.json"

REPO_UNREADABLE_POLICY_BASE="$WORK/unreadable-policy-base"
new_repo "$REPO_UNREADABLE_POLICY_BASE"
BASE_UNREADABLE_POLICY_SHA="$(git -C "$REPO_UNREADABLE_POLICY_BASE" rev-parse HEAD)"
printf 'docs update\n' >> "$REPO_UNREADABLE_POLICY_BASE/README.md"
git -C "$REPO_UNREADABLE_POLICY_BASE" add README.md
git -C "$REPO_UNREADABLE_POLICY_BASE" commit -qm "non-policy change for unreadable policy blob"
LIVE_UNREADABLE_POLICY_SHA="$(git -C "$REPO_UNREADABLE_POLICY_BASE" rev-parse HEAD)"
publish_origin_main "$REPO_UNREADABLE_POLICY_BASE" \
  "$WORK/unreadable-policy-base-origin.git" "$LIVE_UNREADABLE_POLICY_SHA"
POLICY_BLOB_OID="$(git -C "$REPO_UNREADABLE_POLICY_BASE" rev-parse "${BASE_UNREADABLE_POLICY_SHA}:.gira/config.yaml")"
POLICY_BLOB_PATH="$REPO_UNREADABLE_POLICY_BASE/.git/objects/${POLICY_BLOB_OID:0:2}/${POLICY_BLOB_OID:2}"
retain_loose_object "$REPO_UNREADABLE_POLICY_BASE" "$POLICY_BLOB_OID" \
  "$WORK/retained/unreadable-policy-base"
run_case "unreadable_mandatory_policy_blob_base" "$REPO_UNREADABLE_POLICY_BASE" \
  "$BASE_UNREADABLE_POLICY_SHA" 1 "" \
  "error: mandatory policy file absent or unreadable: ${BASE_UNREADABLE_POLICY_SHA}:.gira/config.yaml"
assert_object_still_absent "unreadable_mandatory_policy_blob_base" "$POLICY_BLOB_PATH"

REPO_INVALID_SHA="$WORK/invalid-sha"
new_repo "$REPO_INVALID_SHA"
INVALID_SHA="not-a-40-hex-sha"
publish_origin_main "$REPO_INVALID_SHA" "$WORK/invalid-sha-origin.git" \
  "$(git -C "$REPO_INVALID_SHA" rev-parse HEAD)"
run_case "invalid_base_sha" "$REPO_INVALID_SHA" "$INVALID_SHA" \
  1 "" "error: commit tree unavailable or unreadable: ${INVALID_SHA}"

printf 'SCRATCH=%s\n' "$WORK"
printf 'SUMMARY: PASS=%d FAIL=%d\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
