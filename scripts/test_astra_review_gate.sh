#!/bin/sh
set -eu

# Conformance tests for the split Astra review gate (17 cases):
#   - request-astra-review.sh: exit 0/1/2 only, ZERO verdict words in stdout+stderr,
#     strict input validation, masks raw herdr failure output
#   - verify-astra-review.sh:  gira:independent-review/v1 PR review receipts,
#     base-commit policy, live PR head/base binding, unresolved finding persistence,
#     malformed supersession, active CHANGES_REQUESTED, strict 0/1/2/3 exits

ROOT_DIR="$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)"
REQ="${ROOT_DIR}/scripts/request-astra-review.sh"
VER="${ROOT_DIR}/scripts/verify-astra-review.sh"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

PASS=0
fail() {
  echo "FAIL: $1" >&2
  exit 1
}
pass() {
  PASS=$((PASS + 1))
  echo "PASS [$PASS]: $1"
}

assert_no_verdict_words() {
  text="$1"
  label="$2"
  case "$text" in
    *"확인됨"*|*"확인 안 됨"*|*"관측 불가"*)
      fail "${label}: output must not contain verdict words: ${text}"
      ;;
  esac
}

HEAD_A="1111111111111111111111111111111111111111"
HEAD_B="2222222222222222222222222222222222222222"
BASE_A="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
BASE_B="bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

POLICY_YAML="$(cat <<'EOF'
repo: StatPan/datapan-cli
finish_review_policy: required_or_recorded_independent
recorded_review:
  allowed_recorders:
    - review-bot
  allowed_base_branches:
    - dev
EOF
)"

make_herdr() {
  dir="$1"; exit_code="$2"; body_out="$3"; sentinel="$4"
  mkdir -p "$dir"
  cat > "${dir}/herdr" <<EOF
#!/bin/sh
echo "invoked" >> "${sentinel}"
printf '%s\n' "${body_out}"
exit ${exit_code}
EOF
  chmod +x "${dir}/herdr"
}

make_gh_fixture() {
  dir="$1"; head_sha="$2"; base_ref="$3"; base_sha="$4"; policy_text="$5"; reviews_json="$6"
  mkdir -p "$dir"
  python3 - "$dir" "$head_sha" "$base_ref" "$base_sha" "$policy_text" "$reviews_json" <<'PY'
import base64, json, os, sys
d, head_sha, base_ref, base_sha, policy_text, reviews_json = sys.argv[1:7]
open(os.path.join(d, "pr.json"), "w", encoding="utf-8").write(json.dumps({
    "head": {"sha": head_sha},
    "base": {"ref": base_ref, "sha": base_sha},
}))
open(os.path.join(d, "cfg.json"), "w", encoding="utf-8").write(json.dumps({
    "type": "file",
    "path": ".gira/config.yaml",
    "encoding": "base64",
    "content": base64.b64encode(policy_text.encode("utf-8")).decode("ascii"),
}))
open(os.path.join(d, "reviews.json"), "w", encoding="utf-8").write(reviews_json)
PY
  cat > "${dir}/gh" <<EOF
#!/bin/sh
if [ "\$1" = "api" ]; then
  case "\$2" in
    repos/*/pulls/*/reviews)
      cat "${dir}/reviews.json"
      exit 0
      ;;
    repos/*/pulls/*)
      cat "${dir}/pr.json"
      exit 0
      ;;
    repos/*/contents/.gira/config.yaml)
      cat "${dir}/cfg.json"
      exit 0
      ;;
    repos/*/contents/.gira/config.toml)
      echo "HTTP 404 Not Found" >&2
      exit 1
      ;;
  esac
fi
exit 1
EOF
  chmod +x "${dir}/gh"
}

receipt_body() {
  python3 - "$@" <<'PY'
import json, sys
verdict, head, base_ref, base_sha, recorder, rev_id, imp_id, indep, findings_json, sup_json = sys.argv[1:11]
obj = {
    "schema_version": "gira-independent-review/v1",
    "repository": "StatPan/datapan-cli",
    "pull_request": 256,
    "head_sha": head,
    "base_ref": base_ref,
    "base_sha": base_sha,
    "verdict": verdict,
    "reviewer": {"id": rev_id, "kind": "ai", "run_ref": f"https://example.test/{rev_id}"},
    "implementer": {"id": imp_id, "kind": "ai", "run_ref": f"https://example.test/{imp_id}"},
    "recorder": recorder,
    "independent": indep == "true",
    "evidence_refs": ["https://github.com/StatPan/datapan-cli/pull/256"],
    "findings": json.loads(findings_json),
    "limitations": ["No live provider calls executed."],
}
sup = json.loads(sup_json)
if sup:
    obj["supersedes_review_ids"] = sup
print("<!-- gira:independent-review/v1 -->\n" + json.dumps(obj))
PY
}

review_json() {
  python3 - "$@" <<'PY'
import json, sys
rid, state, commit_id, login, submitted_at, body = sys.argv[1:7]
print(json.dumps({
    "id": int(rid),
    "state": state,
    "commit_id": commit_id,
    "user": {"login": login},
    "submitted_at": submitted_at,
    "body": body,
}))
PY
}

# --- request tests (1-6) ---
SENT1="${TMP}/sent1"; make_herdr "${TMP}/h1" 0 "ok" "$SENT1"
set +e
env PATH="${TMP}/h1:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-1 --scope s --acceptance a --dry-run >"${TMP}/o1" 2>"${TMP}/e1"
rc=$?; set -e
[ "$rc" -eq 0 ] && [ ! -e "$SENT1" ] || fail "test 1"
assert_no_verdict_words "$(cat "${TMP}/o1")$(cat "${TMP}/e1")" "test 1"
pass "request --dry-run exits 0, no send, zero verdict words"

SENT2="${TMP}/sent2"; make_herdr "${TMP}/h2" 0 '{"type":"agent_prompted"}' "$SENT2"
set +e
env PATH="${TMP}/h2:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-2 --scope s --acceptance a >"${TMP}/o2" 2>"${TMP}/e2"
rc=$?; set -e
[ "$rc" -eq 0 ] && [ -e "$SENT2" ] || fail "test 2"
assert_no_verdict_words "$(cat "${TMP}/o2")$(cat "${TMP}/e2")" "test 2"
[ "$(cat "${TMP}/o2")" = "REQUEST_SENT request_id=req-2 repo=StatPan/datapan-cli pr=256 head=${HEAD_A}" ] || fail "test 2 stdout"
pass "request live prints exact REQUEST_SENT single line, zero verdict words"

set +e
env PATH="/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-3 --scope s --acceptance a >"${TMP}/o3" 2>"${TMP}/e3"
rc=$?; set -e
[ "$rc" -eq 1 ] && [ ! -s "${TMP}/o3" ] || fail "test 3"
assert_no_verdict_words "$(cat "${TMP}/o3")$(cat "${TMP}/e3")" "test 3"
pass "request missing herdr exits 1, zero verdict words"

SENT4="${TMP}/sent4"; make_herdr "${TMP}/h4" 2 "leak 확인됨 확인 안 됨 관측 불가" "$SENT4"
set +e
env PATH="${TMP}/h4:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-4 --scope s --acceptance a >"${TMP}/o4" 2>"${TMP}/e4"
rc=$?; set -e
[ "$rc" -eq 1 ] && [ ! -s "${TMP}/o4" ] || fail "test 4"
assert_no_verdict_words "$(cat "${TMP}/o4")$(cat "${TMP}/e4")" "test 4"
grep -q "herdr_exit=2" "${TMP}/e4" || fail "test 4 missing herdr_exit"
pass "request masks raw herdr failure output (exit 1, zero verdict words)"

SENT5="${TMP}/sent5"; make_herdr "${TMP}/h5" 0 "ok" "$SENT5"
for bad in "--pr --dry-run --scope s --acceptance a" "--pr 256 --scope s --acceptance --dry-run"; do
  set +e
  # shellcheck disable=SC2086
  env PATH="${TMP}/h5:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --head "$HEAD_A" $bad >/dev/null 2>"${TMP}/e5"
  rc=$?; set -e
  [ "$rc" -eq 2 ] && [ ! -e "$SENT5" ] || fail "test 5 ($bad)"
  assert_no_verdict_words "$(cat "${TMP}/e5")" "test 5"
done
pass "request rejects option-like flag values without invoking herdr (exit 2)"

SENT6="${TMP}/sent6"; make_herdr "${TMP}/h6" 0 "ok" "$SENT6"
for args in "--pr 256 --head ${HEAD_A} --request-id bad! --scope s --acceptance a" "--pr 256 --head 1111111 --scope s --acceptance a" "--pr abc --head ${HEAD_A} --scope s --acceptance a"; do
  set +e
  # shellcheck disable=SC2086
  env PATH="${TMP}/h6:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli $args >/dev/null 2>"${TMP}/e6"
  rc=$?; set -e
  [ "$rc" -eq 2 ] && [ ! -e "$SENT6" ] || fail "test 6 ($args)"
done
pass "request rejects malformed request_id, short head, non-numeric pr (exit 2)"

# --- verify receipt tests (7-17) ---
# 7. Valid current GO receipt -> exit 0
B7="$(receipt_body GO "$HEAD_A" dev "$BASE_A" review-bot rev-1 imp-1 true '[]' '[]')"
R7="[$(review_json 101 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B7")]"
make_gh_fixture "${TMP}/g7" "$HEAD_A" dev "$BASE_A" "$POLICY_YAML" "$R7"
env PATH="${TMP}/g7:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" >/dev/null || fail "test 7"
pass "verify valid current-head/base GO receipt exits 0"

# 8. Current BLOCKED receipt with open blocking finding -> exit 3
F_OPEN='[{"id":"F1","severity":"blocking","status":"open","summary":"Missing check","evidence_refs":["https://github.com/StatPan/datapan-cli/pull/256"]}]'
F_RES='[{"id":"F1","severity":"blocking","status":"resolved","summary":"Fixed check","evidence_refs":["https://github.com/StatPan/datapan-cli/pull/256"]}]'
B8="$(receipt_body BLOCKED "$HEAD_A" dev "$BASE_A" review-bot rev-1 imp-1 true "$F_OPEN" '[]')"
R8="[$(review_json 102 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B8")]"
make_gh_fixture "${TMP}/g8" "$HEAD_A" dev "$BASE_A" "$POLICY_YAML" "$R8"
set +e; env PATH="${TMP}/g8:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 3 ] || fail "test 8 exit=$rc want 3"
pass "verify current BLOCKED receipt exits 3"

# 9. Earlier BLOCKED open finding is NOT erased by later empty GO on new head -> exit 3
B9_GO="$(receipt_body GO "$HEAD_B" dev "$BASE_A" review-bot rev-1 imp-1 true '[]' '[]')"
R9="[$(review_json 103 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B8"),$(review_json 104 COMMENTED "$HEAD_B" review-bot 2026-12-23T10:05:00Z "$B9_GO")]"
make_gh_fixture "${TMP}/g9" "$HEAD_B" dev "$BASE_A" "$POLICY_YAML" "$R9"
set +e; env PATH="${TMP}/g9:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 3 ] || fail "test 9 exit=$rc want 3"
pass "verify open blocking finding persists across later empty GO (exit 3)"

# 10. Resolving open finding with evidence refs clears blocker -> exit 0
B10_GO="$(receipt_body GO "$HEAD_B" dev "$BASE_A" review-bot rev-1 imp-1 true "$F_RES" '[]')"
R10="[$(review_json 105 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B8"),$(review_json 106 COMMENTED "$HEAD_B" review-bot 2026-12-23T10:05:00Z "$B10_GO")]"
make_gh_fixture "${TMP}/g10" "$HEAD_B" dev "$BASE_A" "$POLICY_YAML" "$R10"
env PATH="${TMP}/g10:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null || fail "test 10"
pass "verify explicit resolved finding with evidence refs clears blocker (exit 0)"

# 11. Stale head mismatch (caller passes old --head or remote PR moved) -> exit 1
make_gh_fixture "${TMP}/g11" "$HEAD_B" dev "$BASE_A" "$POLICY_YAML" "$R7"
set +e; env PATH="${TMP}/g11:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 11a exit=$rc want 1"
set +e; env PATH="${TMP}/g11:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 11b exit=$rc want 1"
pass "verify rejects stale caller --head and stale receipt head (exit 1)"

# 12. Base SHA mismatch -> exit 1
make_gh_fixture "${TMP}/g12" "$HEAD_A" dev "$BASE_B" "$POLICY_YAML" "$R7"
set +e; env PATH="${TMP}/g12:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 12 exit=$rc want 1"
pass "verify rejects base_sha mismatch (exit 1)"

# 13. Non-allowlisted base branch (e.g. main) -> exit 1
make_gh_fixture "${TMP}/g13" "$HEAD_A" main "$BASE_A" "$POLICY_YAML" "$R7"
set +e; env PATH="${TMP}/g13:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 13 exit=$rc want 1"
pass "verify rejects non-allowlisted base branch (exit 1)"

# 14. Untrusted recorder -> exit 1
B14="$(receipt_body GO "$HEAD_A" dev "$BASE_A" outsider rev-1 imp-1 true '[]' '[]')"
R14="[$(review_json 107 COMMENTED "$HEAD_A" outsider 2026-12-23T10:00:00Z "$B14")]"
make_gh_fixture "${TMP}/g14" "$HEAD_A" dev "$BASE_A" "$POLICY_YAML" "$R14"
set +e; env PATH="${TMP}/g14:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 14 exit=$rc want 1"
pass "verify ignores untrusted recorder (exit 1)"

# 15. Self-review (reviewer==implementer or independent=false) -> exit 1
B15a="$(receipt_body GO "$HEAD_A" dev "$BASE_A" review-bot same-id same-id true '[]' '[]')"
B15b="$(receipt_body GO "$HEAD_A" dev "$BASE_A" review-bot rev-1 imp-1 false '[]' '[]')"
make_gh_fixture "${TMP}/g15a" "$HEAD_A" dev "$BASE_A" "$POLICY_YAML" "[$(review_json 108 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B15a")]"
make_gh_fixture "${TMP}/g15b" "$HEAD_A" dev "$BASE_A" "$POLICY_YAML" "[$(review_json 109 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B15b")]"
set +e; env PATH="${TMP}/g15a:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc1=$?; set -e
set +e; env PATH="${TMP}/g15b:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc2=$?; set -e
[ "$rc1" -eq 1 ] && [ "$rc2" -eq 1 ] || fail "test 15 rc1=$rc1 rc2=$rc2"
pass "verify rejects non-independent or same-ID self-review (exit 1)"

# 16. Malformed trusted receipt blocks until superseded by same recorder -> exit 1 then 0
R16_BAD="[$(review_json 110 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z '<!-- gira:independent-review/v1 --> {"bad":true}')]"
make_gh_fixture "${TMP}/g16a" "$HEAD_A" dev "$BASE_A" "$POLICY_YAML" "$R16_BAD"
set +e; env PATH="${TMP}/g16a:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 16a exit=$rc want 1"
B16_SUP="$(receipt_body GO "$HEAD_A" dev "$BASE_A" review-bot rev-1 imp-1 true '[]' '[110]')"
R16_OK="[$(review_json 110 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z '<!-- gira:independent-review/v1 --> {"bad":true}'),$(review_json 111 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:05:00Z "$B16_SUP")]"
make_gh_fixture "${TMP}/g16b" "$HEAD_A" dev "$BASE_A" "$POLICY_YAML" "$R16_OK"
env PATH="${TMP}/g16b:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null || fail "test 16b"
pass "verify malformed receipt blocks until explicitly superseded by same recorder"

# 17. Active CHANGES_REQUESTED review blocks -> exit 3; usage errors -> exit 2
R17="[$(review_json 112 CHANGES_REQUESTED "$HEAD_A" reviewer-x 2026-12-23T10:01:00Z 'needs fix'),$(review_json 113 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:02:00Z "$B7")]"
make_gh_fixture "${TMP}/g17" "$HEAD_A" dev "$BASE_A" "$POLICY_YAML" "$R17"
set +e; env PATH="${TMP}/g17:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 3 ] || fail "test 17a exit=$rc want 3"
set +e; "$VER" --pr --head "$HEAD_A" >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 2 ] || fail "test 17b exit=$rc want 2"
pass "verify blocks on active CHANGES_REQUESTED (exit 3) and rejects option-like flags (exit 2)"

# 18. verify --help / -h must NOT exit 0 (usage exit 2)
for flag in --help -h; do
  set +e; "$VER" "$flag" >/dev/null 2>&1; rc=$?; set -e
  [ "$rc" -eq 2 ] || fail "test 18 ($flag) exit=$rc want 2"
done
pass "verify --help and -h exit 2 (never 0 without receipt)"

echo "ALL ${PASS} CONFORMANCE TESTS PASSED"
