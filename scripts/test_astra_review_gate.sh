#!/bin/sh
set -eu

# Conformance tests for the hardened Astra review gate:
#   - request-astra-review.sh: exit 0/1/2 only, ZERO verdict words in stdout+stderr
#     (including unknown options & herdr failures), strict input validation
#   - verify-astra-review.sh: gira:independent-review/v1 PR review receipts,
#     base-commit policy (config/independent-review-gate.v1.json at ref=${base_sha}),
#     fail-closed missing/invalid/empty-recorder/wrong-base policy, main allowed when listed,
#     JSON null rejection, strict HTTPS host, separate ID vs run_ref checks,
#     persistent open findings, malformed supersession, active CHANGES_REQUESTED,
#     mandatory acceptance_evidence + falsification, --help/-h exit 2
#   - merge-with-astra-review.sh: pre-merge recheck + --match-head-commit pinning

ROOT_DIR="$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)"
REQ="${ROOT_DIR}/scripts/request-astra-review.sh"
VER="${ROOT_DIR}/scripts/verify-astra-review.sh"
MRG="${ROOT_DIR}/scripts/merge-with-astra-review.sh"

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
  text="$1"; label="$2"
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

POLICY_JSON="$(cat <<'EOF'
{
  "schema_version": "independent-review-gate/v1",
  "policy": "required_or_recorded_independent",
  "allowed_recorders": [
    "review-bot"
  ],
  "allowed_base_branches": [
    "main"
  ]
}
EOF
)"

POLICY_DEV_ONLY="$(cat <<'EOF'
{
  "schema_version": "independent-review-gate/v1",
  "policy": "required_or_recorded_independent",
  "allowed_recorders": [
    "review-bot"
  ],
  "allowed_base_branches": [
    "dev"
  ]
}
EOF
)"

POLICY_EMPTY_RECORDERS="$(cat <<'EOF'
{
  "schema_version": "independent-review-gate/v1",
  "policy": "required_or_recorded_independent",
  "allowed_recorders": [],
  "allowed_base_branches": [
    "main"
  ]
}
EOF
)"

POLICY_BAD_SCHEMA="$(cat <<'EOF'
{
  "schema_version": "independent-review-gate/v0",
  "policy": "required_or_recorded_independent",
  "allowed_recorders": [
    "review-bot"
  ],
  "allowed_base_branches": [
    "main"
  ]
}
EOF
)"

POLICY_POLICY_NONE="$(cat <<'EOF'
{
  "schema_version": "independent-review-gate/v1",
  "policy": "none",
  "allowed_recorders": [
    "review-bot"
  ],
  "allowed_base_branches": [
    "main"
  ]
}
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
  yaml_mode="${7:-ok}" # ok | 404 | 500
  merge_log="${8:-${dir}/merge.log}"
  pr_author="${9:-pr-author}"
  live_tip_sha="${10:-${base_sha}}"
  tip_policy_text="${11:-${policy_text}}"
  mkdir -p "$dir"
  python3 - "$dir" "$head_sha" "$base_ref" "$base_sha" "$policy_text" "$reviews_json" "$pr_author" "$live_tip_sha" "$tip_policy_text" <<'PY'
import base64, hashlib, json, os, sys
d, head_sha, base_ref, base_sha, policy_text, reviews_json, pr_author, live_tip_sha, tip_policy_text = sys.argv[1:10]
open(os.path.join(d, "pr.json"), "w", encoding="utf-8").write(json.dumps({
    "head": {"sha": head_sha},
    "base": {"ref": base_ref, "sha": base_sha},
    "user": {"login": pr_author},
}))
def write_cfg(fname, text):
    raw = text.encode("utf-8")
    blob_sha = hashlib.sha1(b"blob " + str(len(raw)).encode("ascii") + b"\0" + raw).hexdigest()
    open(os.path.join(d, fname), "w", encoding="utf-8").write(json.dumps({
        "type": "file",
        "path": "config/independent-review-gate.v1.json",
        "sha": blob_sha,
        "encoding": "base64",
        "content": base64.b64encode(raw).decode("ascii"),
    }))
write_cfg("cfg.json", policy_text)
write_cfg("cfg_tip.json", tip_policy_text)
open(os.path.join(d, "base_ref.json"), "w", encoding="utf-8").write(json.dumps({
    "object": {"sha": live_tip_sha},
}))
open(os.path.join(d, "reviews.json"), "w", encoding="utf-8").write(reviews_json)
PY
  cat > "${dir}/gh" <<EOF
#!/bin/sh
if [ "\$1" = "pr" ] && [ "\$2" = "merge" ]; then
  echo "\$*" >> "${merge_log}"
  exit 0
fi
if [ "\$1" = "api" ]; then
  case "\$2" in
    repos/*/pulls/*/reviews)
      cat "${dir}/reviews.json"
      exit 0
      ;;
    repos/*/pulls/*)
      if [ "\${3-}" = "--jq" ]; then
        printf '%s\n' "${head_sha}"
      else
        cat "${dir}/pr.json"
      fi
      exit 0
      ;;
    repos/*/git/ref/heads/*)
      if [ "${live_tip_sha}" = "error" ]; then
        echo "HTTP 500 Internal Server Error" >&2
        exit 1
      fi
      cat "${dir}/base_ref.json"
      exit 0
      ;;
    repos/*/contents/config/independent-review-gate.v1.json)
      case "\$*" in
        *"ref=${base_sha}"*)
          if [ "${yaml_mode}" = "404" ]; then
            echo "HTTP 404 Not Found" >&2
            exit 1
          fi
          if [ "${yaml_mode}" = "500" ]; then
            echo "HTTP 500 Internal Server Error" >&2
            exit 1
          fi
          cat "${dir}/cfg.json"
          exit 0
          ;;
        *"ref=${live_tip_sha}"*)
          cat "${dir}/cfg_tip.json"
          exit 0
          ;;
        *)
          echo "wrong ref" >&2
          exit 9
          ;;
      esac
      ;;
    repos/*/contents/.gira/config.*)
      echo "LEGACY_POLICY_TOUCHED" >> "${dir}/legacy.log"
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
verdict, head, base_ref, base_sha, recorder, rev_id, rev_ref, imp_id, imp_ref, indep, evidence_json, findings_json, sup_json = sys.argv[1:14]
acc_json = sys.argv[14] if len(sys.argv) > 14 else json.dumps([{
    "criterion": "CLI built binary runs cleanly",
    "command": "datapan version --json",
    "observed_output": "{\"version\":\"0.1.47\"}",
    "status": "met",
    "environment": "real",
}])
fals_json = sys.argv[15] if len(sys.argv) > 15 else json.dumps({
    "if_wrong_signal": "non-zero exit or invalid JSON",
    "observed": "exit 0 with valid version JSON",
})
def parse_opt(v):
    return None if v == "__NULL__" else v
obj = {
    "schema_version": "gira-independent-review/v1",
    "repository": "StatPan/datapan-cli",
    "pull_request": 256,
    "head_sha": head,
    "base_ref": base_ref,
    "base_sha": base_sha,
    "verdict": verdict,
    "reviewer": {"id": parse_opt(rev_id), "kind": "ai", "run_ref": parse_opt(rev_ref)},
    "implementer": {"id": parse_opt(imp_id), "kind": "ai", "run_ref": parse_opt(imp_ref)},
    "recorder": recorder,
    "independent": indep == "true",
    "evidence_refs": json.loads(evidence_json),
    "findings": json.loads(findings_json),
    "limitations": ["No live provider calls executed."],
}
if acc_json != "__OMIT__":
    obj["acceptance_evidence"] = json.loads(acc_json)
if fals_json != "__OMIT__":
    obj["falsification"] = json.loads(fals_json)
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

EV_OK='["https://github.com/StatPan/datapan-cli/pull/256"]'
F_OPEN='[{"id":"F1","severity":"blocking","status":"open","summary":"Missing check","evidence_refs":["https://github.com/StatPan/datapan-cli/pull/256"]}]'
F_RES='[{"id":"F1","severity":"blocking","status":"resolved","summary":"Fixed check","evidence_refs":["https://github.com/StatPan/datapan-cli/pull/256"]}]'

# --- request tests (1-7) ---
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

# 7. Unknown option containing verdict word does not echo it
set +e
"$REQ" --unknown=확인됨 >"${TMP}/o7" 2>"${TMP}/e7"
rc=$?; set -e
[ "$rc" -eq 2 ] || fail "test 7 exit=$rc want 2"
assert_no_verdict_words "$(cat "${TMP}/o7")$(cat "${TMP}/e7")" "test 7"
pass "request unknown option never echoes raw verdict word (exit 2)"

# --- verify receipt tests (8-25) ---
B_OK="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
R_OK="[$(review_json 101 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_OK")]"
make_gh_fixture "${TMP}/g8" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK"
env PATH="${TMP}/g8:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" >/dev/null || fail "test 8"
[ ! -e "${TMP}/g8/legacy.log" ] || fail "test 8 touched legacy .gira policy"
pass "verify valid current-head/base GO receipt on main with gate JSON at ref=base_sha exits 0"

B_BLK="$(receipt_body BLOCKED "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" "$F_OPEN" '[]')"
R_BLK="[$(review_json 102 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_BLK")]"
make_gh_fixture "${TMP}/g9" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_BLK"
set +e; env PATH="${TMP}/g9:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 3 ] || fail "test 9 exit=$rc want 3"
pass "verify current BLOCKED receipt exits 3"

B_GO_B="$(receipt_body GO "$HEAD_B" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
R10="[$(review_json 103 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_BLK"),$(review_json 104 COMMENTED "$HEAD_B" review-bot 2026-12-23T10:05:00Z "$B_GO_B")]"
make_gh_fixture "${TMP}/g10" "$HEAD_B" main "$BASE_A" "$POLICY_JSON" "$R10"
set +e; env PATH="${TMP}/g10:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 3 ] || fail "test 10 exit=$rc want 3"
pass "verify open blocking finding persists across later empty GO (exit 3)"

B_RES="$(receipt_body GO "$HEAD_B" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" "$F_RES" '[]')"
R11="[$(review_json 105 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_BLK"),$(review_json 106 COMMENTED "$HEAD_B" review-bot 2026-12-23T10:05:00Z "$B_RES")]"
make_gh_fixture "${TMP}/g11" "$HEAD_B" main "$BASE_A" "$POLICY_JSON" "$R11"
env PATH="${TMP}/g11:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null || fail "test 11"
pass "verify explicit resolved finding with evidence refs clears blocker (exit 0)"

make_gh_fixture "${TMP}/g12" "$HEAD_B" main "$BASE_A" "$POLICY_JSON" "$R_OK"
set +e; env PATH="${TMP}/g12:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 12 exit=$rc want 1"
pass "verify rejects stale caller --head and stale receipt head (exit 1)"

make_gh_fixture "${TMP}/g13" "$HEAD_A" main "$BASE_B" "$POLICY_JSON" "$R_OK"
set +e; env PATH="${TMP}/g13:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 13 exit=$rc want 1"
pass "verify rejects base_sha mismatch (exit 1)"

make_gh_fixture "${TMP}/g14" "$HEAD_A" main "$BASE_A" "$POLICY_DEV_ONLY" "$R_OK"
set +e; env PATH="${TMP}/g14:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 14 exit=$rc want 1"
pass "verify rejects PR base_ref not in allowed_base_branches (exit 1)"

make_gh_fixture "${TMP}/g15a" "$HEAD_A" main "$BASE_A" "$POLICY_EMPTY_RECORDERS" "$R_OK"
make_gh_fixture "${TMP}/g15b" "$HEAD_A" main "$BASE_A" "$POLICY_BAD_SCHEMA" "$R_OK"
make_gh_fixture "${TMP}/g15c" "$HEAD_A" main "$BASE_A" "$POLICY_POLICY_NONE" "$R_OK"
make_gh_fixture "${TMP}/g15d" "$HEAD_A" main "$BASE_A" "{not-json" "$R_OK"
for gd in g15a g15b g15c g15d; do
  set +e; env PATH="${TMP}/${gd}:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
  [ "$rc" -eq 1 ] || fail "test 15 (${gd}) exit=$rc want 1"
done
pass "verify fails closed on empty allowed_recorders, bad schema, policy=none, and invalid JSON (exit 1)"

B_NULL_IMP="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 __NULL__ https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
B_NULL_REF="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 __NULL__ imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
make_gh_fixture "${TMP}/g16a" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 107 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_NULL_IMP")]"
make_gh_fixture "${TMP}/g16b" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 108 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_NULL_REF")]"
set +e; env PATH="${TMP}/g16a:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc1=$?; set -e
set +e; env PATH="${TMP}/g16b:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc2=$?; set -e
[ "$rc1" -eq 1 ] && [ "$rc2" -eq 1 ] || fail "test 16 rc1=$rc1 rc2=$rc2"
pass "verify rejects JSON null in implementer.id and reviewer.run_ref (exit 1)"

B_SAME_ID="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot same-id https://example.test/rev-1 same-id https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
B_SAME_REF="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/same imp-1 https://example.test/same true "$EV_OK" '[]' '[]')"
B_FALSE="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 false "$EV_OK" '[]' '[]')"
make_gh_fixture "${TMP}/g17a" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 109 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_SAME_ID")]"
make_gh_fixture "${TMP}/g17b" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 110 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_SAME_REF")]"
make_gh_fixture "${TMP}/g17c" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 111 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_FALSE")]"
set +e; env PATH="${TMP}/g17a:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; r1=$?; set -e
set +e; env PATH="${TMP}/g17b:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; r2=$?; set -e
set +e; env PATH="${TMP}/g17c:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; r3=$?; set -e
[ "$r1" -eq 1 ] && [ "$r2" -eq 1 ] && [ "$r3" -eq 1 ] || fail "test 17 r1=$r1 r2=$r2 r3=$r3"
pass "verify independently rejects same ID, same run_ref, and independent=false"

for bad_url in "https://bad host.example/pr/1" "https://bad..test/pr/1" "https://ok.test:abc/pr/1" "https://./pr/1"; do
  B_BAD_URL="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "[\"${bad_url}\"]" '[]' '[]')"
  rm -rf "${TMP}/g18"
  make_gh_fixture "${TMP}/g18" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 112 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_BAD_URL")]"
  set +e; env PATH="${TMP}/g18:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
  [ "$rc" -eq 1 ] || fail "test 18 (${bad_url}) exit=$rc want 1"
done
pass "verify rejects malformed HTTPS URLs (space, empty label, bad port, dot host)"

# 18b. Same GitHub account (pr_author == recorder) with distinct reviewer/implementer run IDs is allowed (exit 0)
make_gh_fixture "${TMP}/g18b" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "ok" "${TMP}/g18b/merge.log" "review-bot"
env PATH="${TMP}/g18b:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null || fail "test 18b expected exit 0"
pass "verify allows same GitHub account when reviewer/implementer run IDs and run_refs are distinct (exit 0)"

make_gh_fixture "${TMP}/g19a" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "404"
make_gh_fixture "${TMP}/g19b" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "500"
set +e; env PATH="${TMP}/g19a:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>&1; rc404=$?; set -e
set +e; env PATH="${TMP}/g19b:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>&1; rc500=$?; set -e
[ "$rc404" -eq 1 ] && [ "$rc500" -eq 1 ] && [ ! -e "${TMP}/g19a/legacy.log" ] && [ ! -e "${TMP}/g19b/legacy.log" ] || fail "test 19 rc404=$rc404 rc500=$rc500"
pass "verify fails closed on missing (404) or unreadable (500) gate JSON without falling back"

B_SUP="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[113]')"
make_gh_fixture "${TMP}/g20a" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 113 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z '<!-- gira:independent-review/v1 --> {"bad":true}')]"
set +e; env PATH="${TMP}/g20a:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 20a exit=$rc want 1"
make_gh_fixture "${TMP}/g20b" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 113 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z '<!-- gira:independent-review/v1 --> {"bad":true}'),$(review_json 114 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:05:00Z "$B_SUP")]"
env PATH="${TMP}/g20b:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null || fail "test 20b"
pass "verify malformed receipt blocks until explicitly superseded by same recorder"

B_UNTRUSTED="$(receipt_body GO "$HEAD_A" main "$BASE_A" outsider rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
make_gh_fixture "${TMP}/g21" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 115 COMMENTED "$HEAD_A" outsider 2026-12-23T10:00:00Z "$B_UNTRUSTED")]"
set +e; env PATH="${TMP}/g21:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 21 exit=$rc want 1"
pass "verify ignores untrusted recorder (exit 1)"

R22="[$(review_json 116 CHANGES_REQUESTED "$HEAD_A" reviewer-x 2026-12-23T10:01:00Z 'needs fix'),$(review_json 117 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:02:00Z "$B_OK")]"
make_gh_fixture "${TMP}/g22" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R22"
set +e; env PATH="${TMP}/g22:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 3 ] || fail "test 22 exit=$rc want 3"
pass "verify blocks on active CHANGES_REQUESTED (exit 3)"

for flag in --help -h; do
  set +e; "$VER" "$flag" >/dev/null 2>&1; rc=$?; set -e
  [ "$rc" -eq 2 ] || fail "test 23 ($flag) exit=$rc want 2"
done
set +e; "$VER" --unknown=확인됨 >"${TMP}/o23" 2>"${TMP}/e23"; rc=$?; set -e
[ "$rc" -eq 2 ] || fail "test 23 unknown exit=$rc want 2"
assert_no_verdict_words "$(cat "${TMP}/o23")$(cat "${TMP}/e23")" "test 23"
pass "verify --help/-h exit 2 and unknown option never echoes raw input"

# --- merge wrapper tests (24-26) ---
MLOG_OK="${TMP}/m24.log"
make_gh_fixture "${TMP}/g24" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "ok" "$MLOG_OK"
env PATH="${TMP}/g24:/usr/bin:/bin" "$MRG" --repo StatPan/datapan-cli --pr 256 >/dev/null || fail "test 24"
grep -q "pr merge 256 --repo StatPan/datapan-cli --squash --delete-branch --match-head-commit ${HEAD_A}" "$MLOG_OK" || fail "test 24 missing match-head-commit"
grep -q "Verified-by: scripts/verify-astra-review.sh (head=${HEAD_A})" "$MLOG_OK" || fail "test 24 missing Verified-by audit trail"
pass "merge wrapper re-verifies, pins --match-head-commit, and records Verified-by"

MLOG_BLK="${TMP}/m25.log"
make_gh_fixture "${TMP}/g25" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_BLK" "ok" "$MLOG_BLK"
set +e; env PATH="${TMP}/g25:/usr/bin:/bin" "$MRG" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 3 ] && [ ! -e "$MLOG_BLK" ] || fail "test 25 rc=$rc"
pass "merge wrapper blocks merge on BLOCKED receipt without calling gh pr merge (exit 3)"

set +e; "$MRG" --help >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 2 ] || fail "test 26 exit=$rc want 2"
pass "merge wrapper --help exits 2"

# --- behavioral acceptance-evidence & falsification tests (28-33) ---
ACC_VALID='[{"criterion":"c1","command":"cmd","observed_output":"ok","status":"met","environment":"real"}]'
ACC_UNMET='[{"criterion":"c1","command":"cmd","observed_output":"fail","status":"미충족","environment":"real"}]'
ACC_NO_OUT='[{"criterion":"c1","command":"cmd","observed_output":"","status":"met","environment":"real"}]'
ACC_SUB_NO_SCOPE='[{"criterion":"c1","command":"cmd","observed_output":"ok","status":"met","environment":"substitute"}]'
ACC_SUB_OK='[{"criterion":"c1","command":"cmd","observed_output":"ok","status":"충족","environment":"대체","scope_note":"offline mock only"}]'
FALS_OK='{"if_wrong_signal":"exit!=0","observed":"exit=0"}'

run_ev_case() {
  name="$1"; acc="$2"; fals="$3"; want="$4"
  body="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]' "$acc" "$fals")"
  dir="${TMP}/ev_${PASS}"
  rm -rf "$dir"
  make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 201 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$body")]"
  set +e; env PATH="${dir}:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
  [ "$rc" -eq "$want" ] || fail "${name}: exit=${rc}, want ${want}"
  pass "${name}"
}

run_ev_case "GO with empty acceptance_evidence exits 3" '[]' "$FALS_OK" 3
run_ev_case "GO with unmet (미충족) criterion exits 3" "$ACC_UNMET" "$FALS_OK" 3
run_ev_case "GO with empty observed_output exits 3" "$ACC_NO_OUT" "$FALS_OK" 3
run_ev_case "GO with substitute env missing scope_note exits 3" "$ACC_SUB_NO_SCOPE" "$FALS_OK" 3
run_ev_case "GO with missing falsification exits 3" "$ACC_VALID" "__OMIT__" 3
run_ev_case "GO with substitute env + scope_note + falsification exits 0" "$ACC_SUB_OK" "$FALS_OK" 0

# --- shared stale-base guard tests (34-39) ---
make_gh_fixture "${TMP}/g34" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "ok" "${TMP}/g34/merge.log" "pr-author" "$BASE_B" "$POLICY_JSON"
set +e; env PATH="${TMP}/g34:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>"${TMP}/e34"; rc=$?; set -e
[ "$rc" -eq 1 ] && grep -q "reason=base_sha_stale" "${TMP}/e34" || fail "test 34 rc=$rc err=$(cat "${TMP}/e34")"
pass "verify Layer A fails closed with base_sha_stale when live tip != pr.base.sha (exit 1)"

POLICY_JSON_TIP_CHANGED="$(cat <<'EOF'
{
  "schema_version": "independent-review-gate/v1",
  "policy": "required_or_recorded_independent",
  "allowed_recorders": [
    "review-bot",
    "second-recorder"
  ],
  "allowed_base_branches": [
    "main"
  ]
}
EOF
)"
make_gh_fixture "${TMP}/g35" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "ok" "${TMP}/g35/merge.log" "pr-author" "error" "$POLICY_JSON"
set +e; env PATH="${TMP}/g35:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>"${TMP}/e35"; rc=$?; set -e
[ "$rc" -eq 1 ] && grep -q "reason=live_base_tip_unavailable" "${TMP}/e35" || fail "test 35 rc=$rc err=$(cat "${TMP}/e35")"
pass "verify Layer A fails closed with live_base_tip_unavailable on git/ref fetch error (exit 1)"

STALE_CHK="${ROOT_DIR}/scripts/check-stale-base-policy.sh"
GIT_FIX="${TMP}/git_stale"
mkdir -p "$GIT_FIX/.gira" "$GIT_FIX/config"
(
  cd "$GIT_FIX"
  git init -q
  git config user.email "test@example.test"
  git config user.name "Test"
  echo "init" > README.md
  git add README.md
  git commit -qm "no policy yet"
  C_NO_POLICY="$(git rev-parse HEAD)"

  printf '%s\n' "$POLICY_JSON" > config/independent-review-gate.v1.json
  printf 'finish_review_policy: required_or_recorded_independent\n' > .gira/config.yaml
  git add config/independent-review-gate.v1.json .gira/config.yaml
  git commit -qm "add policy"
  C_POLICY_V1="$(git rev-parse HEAD)"

  echo "unrelated" > app.txt
  git add app.txt
  git commit -qm "unrelated change"
  C_UNRELATED="$(git rev-parse HEAD)"

  printf '%s\n' "$POLICY_JSON_TIP_CHANGED" > config/independent-review-gate.v1.json
  git add config/independent-review-gate.v1.json
  git commit -qm "tighten policy"
  C_POLICY_V2="$(git rev-parse HEAD)"

  bash "$STALE_CHK" --base-sha "$C_POLICY_V1" --live-base-sha "$C_UNRELATED" --repo-dir "$GIT_FIX" >"${TMP}/s36" || exit 11
  grep -q "BASE_POLICY_CURRENT" "${TMP}/s36" || exit 15
  set +e
  bash "$STALE_CHK" --base-sha "$C_NO_POLICY" --live-base-sha "$C_POLICY_V1" --repo-dir "$GIT_FIX" >"${TMP}/s37" 2>&1
  rc37=$?
  bash "$STALE_CHK" --base-sha "$C_POLICY_V1" --live-base-sha "$C_POLICY_V2" --repo-dir "$GIT_FIX" >"${TMP}/s38" 2>&1
  rc38=$?
  bash "$STALE_CHK" --base-sha "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef" --live-base-sha "$C_POLICY_V2" --repo-dir "$GIT_FIX" >"${TMP}/s39" 2>&1
  rc39=$?
  set -e
  [ "$rc37" -eq 1 ] && grep -q "STALE_BASE_POLICY_DRIFT" "${TMP}/s37" || exit 12
  [ "$rc38" -eq 1 ] && grep -q "STALE_BASE_POLICY_DRIFT changed=config/independent-review-gate.v1.json" "${TMP}/s38" || exit 13
  [ "$rc39" -eq 1 ] || exit 14
) || fail "stale-base-policy git fixture failed ($?)"
pass "check-stale-base-policy Layer B allows unrelated commits ahead on main (exit 0)"
pass "check-stale-base-policy Layer B blocks PR base predating gate file (exit 1)"
pass "check-stale-base-policy Layer B blocks PR base with gate policy drift (exit 1)"
pass "check-stale-base-policy Layer B fails closed on missing commit SHA (exit 1)"

echo "ALL ${PASS} CONFORMANCE TESTS PASSED"
