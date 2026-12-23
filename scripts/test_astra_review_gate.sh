#!/bin/sh
# shellcheck disable=SC2015
set -eu

# Conformance tests for the hardened Astra review gate:
#   - request-astra-review.sh: exit 0/1/2 only, ZERO verdict words in stdout+stderr
#     (including unknown options & herdr failures), strict input validation
#   - verify-astra-review.sh: gira:independent-review/v1 PR review receipts,
#     base-commit .gira/config.yaml + config/independent-review-gate.v1.json policy,
#     strict duplicate/non-ASCII JSON keys, RFC3339Nano submitted_at, structured
#     evidence PR comment author/target/head/base binding, mandatory
#     acceptance_evidence + falsification, --help/-h exit 2
#   - merge-with-astra-review.sh: pre-merge recheck + delegation to
#     gira ticket finish --expect-head for the single linked ticket
#   - 5 gira oracle fixtures under scripts/testdata/astra-review-gate/

ROOT_DIR="$(CDPATH='' cd -- "$(dirname "$0")/.." && pwd)"
REQ="${ROOT_DIR}/scripts/request-astra-review.sh"
VER="${ROOT_DIR}/scripts/verify-astra-review.sh"
MRG="${ROOT_DIR}/scripts/merge-with-astra-review.sh"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# Keep the active virtualenv interpreter visible inside isolated test PATHs.
if [ -n "${VIRTUAL_ENV:-}" ]; then
  VENV_PREFIX="${VIRTUAL_ENV}/bin:"
else
  VENV_PREFIX=""
fi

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
  comments_json="${12-}"
  closing_refs_json="${13-}"
  gira_cfg_mode="${14:-ok}" # ok | 404 | 500 | no_policy | none | required | invalid_policy | duplicate_policy | nested_policy | bad_utf8
  pr_num="${15:-256}"
  mkdir -p "$dir"
  python3 - "$dir" "$head_sha" "$base_ref" "$base_sha" "$policy_text" "$reviews_json" "$pr_author" "$live_tip_sha" "$tip_policy_text" "$comments_json" "$closing_refs_json" "$gira_cfg_mode" "$pr_num" <<'PY'
import base64, hashlib, json, os, sys
d, head_sha, base_ref, base_sha, policy_text, reviews_json, pr_author, live_tip_sha, tip_policy_text, comments_json, closing_refs_json, gira_cfg_mode, pr_num = sys.argv[1:14]
pr_number = int(pr_num)
open(os.path.join(d, "pr.json"), "w", encoding="utf-8").write(json.dumps({
    "number": pr_number,
    "title": "review gate test",
    "head": {"sha": head_sha},
    "base": {"ref": base_ref, "sha": base_sha},
    "user": {"login": pr_author},
}))
if closing_refs_json == "":
    closing_refs_json = json.dumps({
        "closingIssuesReferences": [{
            "number": 255,
            "repository": {
                "name": "datapan-cli",
                "owner": {"login": "StatPan"},
            },
        }],
    })
open(os.path.join(d, "closing.json"), "w", encoding="utf-8").write(closing_refs_json)
def write_cfg(fname, path, text):
    raw = text.encode("utf-8") if isinstance(text, str) else text
    blob_sha = hashlib.sha1(b"blob " + str(len(raw)).encode("ascii") + b"\0" + raw).hexdigest()
    open(os.path.join(d, fname), "w", encoding="utf-8").write(json.dumps({
        "type": "file",
        "path": path,
        "sha": blob_sha,
        "encoding": "base64",
        "content": base64.b64encode(raw).decode("ascii"),
    }))
write_cfg("cfg.json", "config/independent-review-gate.v1.json", policy_text)
write_cfg("cfg_tip.json", "config/independent-review-gate.v1.json", tip_policy_text)
gira_configs = {
    "ok": "repo: StatPan/datapan-cli\nfinish_review_policy: required_or_recorded_independent\nbranch_policy:\n  mode: github-flow\n",
    "no_policy": "repo: StatPan/datapan-cli\nbranch_policy:\n  mode: github-flow\n",
    "none": "repo: StatPan/datapan-cli\nfinish_review_policy: none\n",
    "required": "repo: StatPan/datapan-cli\nfinish_review_policy: required\n",
    "invalid_policy": "repo: StatPan/datapan-cli\nfinish_review_policy: bogus\n",
    "duplicate_policy": "finish_review_policy: required_or_recorded_independent\nfinish_review_policy: required_or_recorded_independent\n",
    "nested_policy": "review:\n  finish_review_policy: required_or_recorded_independent\n",
}
gira_cfg_text = gira_configs.get(gira_cfg_mode, gira_configs["ok"])
gira_cfg_raw = b"\xff\xfeinvalid" if gira_cfg_mode == "bad_utf8" else gira_cfg_text.encode("utf-8")
write_cfg("gira_cfg.json", ".gira/config.yaml", gira_cfg_raw)
open(os.path.join(d, "base_ref.json"), "w", encoding="utf-8").write(json.dumps({
    "object": {"sha": live_tip_sha},
}))
open(os.path.join(d, "reviews.json"), "w", encoding="utf-8").write(reviews_json)
if comments_json == "":
    evidence_body = "<!-- gira:independent-review-evidence/v1 -->\n" + json.dumps({
        "schema_version": "gira-independent-review-evidence/v1",
        "repository": "StatPan/datapan-cli",
        "pull_request": pr_number,
        "head_sha": head_sha,
        "base_ref": base_ref,
        "base_sha": base_sha,
        "acceptance_evidence": [{
            "criterion": "CLI built binary runs cleanly",
            "command": "datapan version --json",
            "observed_output": "{\"version\":\"0.1.47\"}",
            "status": "met",
            "environment": "real",
        }],
        "falsification": {
            "if_wrong_signal": "non-zero exit or invalid JSON",
            "observed": "exit 0 with valid version JSON",
        },
    })
    comments_json = json.dumps([{
        "id": 9001,
        "user": {"login": "review-bot"},
        "html_url": f"https://github.com/StatPan/datapan-cli/pull/{pr_number}#issuecomment-9001",
        "body": evidence_body,
    }])
open(os.path.join(d, "comments.json"), "w", encoding="utf-8").write(comments_json)
PY
  cat > "${dir}/gh" <<EOF
#!/bin/sh
if [ "\$1" = "pr" ] && [ "\$2" = "merge" ]; then
  echo "\$*" >> "${merge_log}"
  exit 0
fi
if [ "\$1" = "pr" ] && [ "\$2" = "view" ]; then
  cat "${dir}/closing.json"
  exit 0
fi
if [ "\$1" = "api" ]; then
  case "\$2" in
    repos/*/pulls/*/reviews)
      cat "${dir}/reviews.json"
      exit 0
      ;;
    repos/*/issues/*/comments)
      cat "${dir}/comments.json"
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
    repos/*/contents/.gira/config.yaml)
      if [ "${gira_cfg_mode}" = "404" ]; then
        echo "HTTP 404 Not Found" >&2
        exit 1
      fi
      if [ "${gira_cfg_mode}" = "500" ]; then
        echo "HTTP 500 Internal Server Error" >&2
        exit 1
      fi
      cat "${dir}/gira_cfg.json"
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
  cat > "${dir}/gira" <<EOF
#!/bin/sh
printf '%s\n' "\$*" >> "${dir}/gira.log"
exit 0
EOF
  chmod +x "${dir}/gira"
}

receipt_body() {
  python3 - "$@" <<'PY'
import json, sys
verdict, head, base_ref, base_sha, recorder, rev_id, rev_ref, imp_id, imp_ref, indep, evidence_json, findings_json, sup_json = sys.argv[1:14]
pr_num = int(sys.argv[14]) if len(sys.argv) > 14 else 256
def parse_opt(v):
    return None if v == "__NULL__" else v
obj = {
    "schema_version": "gira-independent-review/v1",
    "repository": "StatPan/datapan-cli",
    "pull_request": pr_num,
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
sup = json.loads(sup_json)
if sup:
    obj["supersedes_review_ids"] = sup
print("<!-- gira:independent-review/v1 -->\n" + json.dumps(obj))
PY
}

receipt_with_extended_fields() {
  python3 - "$1" <<'PY'
import json, sys
marker = "<!-- gira:independent-review/v1 -->"
trimmed = sys.argv[1].strip()
assert trimmed.startswith(marker)
obj = json.loads(trimmed[len(marker):].strip())
obj["acceptance_evidence"] = [{
    "criterion": "c1",
    "command": "cmd",
    "observed_output": "ok",
    "status": "met",
    "environment": "real",
}]
obj["falsification"] = {"if_wrong_signal": "x", "observed": "y"}
obj["code_notes"] = ["note"]
print(marker + "\n" + json.dumps(obj))
PY
}

evidence_body() {
  python3 - "$@" <<'PY'
import json, sys
head, base_ref, base_sha, acc_json, fals_json = sys.argv[1:6]
code_notes_json = sys.argv[6] if len(sys.argv) > 6 else "__OMIT__"
repo = sys.argv[7] if len(sys.argv) > 7 else "StatPan/datapan-cli"
pr_num = int(sys.argv[8]) if len(sys.argv) > 8 else 256
schema = sys.argv[9] if len(sys.argv) > 9 else "gira-independent-review-evidence/v1"
obj = {
    "schema_version": schema,
    "repository": repo,
    "pull_request": pr_num,
    "head_sha": head,
    "base_ref": base_ref,
    "base_sha": base_sha,
}
if acc_json != "__OMIT__":
    obj["acceptance_evidence"] = json.loads(acc_json)
if fals_json != "__OMIT__":
    obj["falsification"] = json.loads(fals_json)
if code_notes_json != "__OMIT__":
    obj["code_notes"] = json.loads(code_notes_json)
print("<!-- gira:independent-review-evidence/v1 -->\n" + json.dumps(obj))
PY
}

comment_json() {
  python3 - "$@" <<'PY'
import json, sys
cid, login, html_url, body = sys.argv[1:5]
print(json.dumps({
    "id": int(cid),
    "user": {"login": login},
    "html_url": html_url,
    "body": body,
}))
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

EV_URL='https://github.com/StatPan/datapan-cli/pull/256#issuecomment-9001'
EV_OK="[\"${EV_URL}\"]"
F_OPEN='[{"id":"F1","severity":"blocking","status":"open","summary":"Missing check","evidence_refs":["https://github.com/StatPan/datapan-cli/pull/256"]}]'
F_RES='[{"id":"F1","severity":"blocking","status":"resolved","summary":"Fixed check","evidence_refs":["https://github.com/StatPan/datapan-cli/pull/256"]}]'

# --- request tests (1-7) ---
SENT1="${TMP}/sent1"; make_herdr "${TMP}/h1" 0 "ok" "$SENT1"
set +e
env PATH="${TMP}/h1:${VENV_PREFIX}/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-1 --scope s --acceptance a --dry-run >"${TMP}/o1" 2>"${TMP}/e1"
rc=$?; set -e
[ "$rc" -eq 0 ] && [ ! -e "$SENT1" ] || fail "test 1"
assert_no_verdict_words "$(cat "${TMP}/o1")$(cat "${TMP}/e1")" "test 1"
pass "request --dry-run exits 0, no send, zero verdict words"

SENT2="${TMP}/sent2"; make_herdr "${TMP}/h2" 0 '{"type":"agent_prompted"}' "$SENT2"
set +e
env PATH="${TMP}/h2:${VENV_PREFIX}/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-2 --scope s --acceptance a >"${TMP}/o2" 2>"${TMP}/e2"
rc=$?; set -e
[ "$rc" -eq 0 ] && [ -e "$SENT2" ] || fail "test 2"
assert_no_verdict_words "$(cat "${TMP}/o2")$(cat "${TMP}/e2")" "test 2"
[ "$(cat "${TMP}/o2")" = "REQUEST_SENT request_id=req-2 repo=StatPan/datapan-cli pr=256 head=${HEAD_A}" ] || fail "test 2 stdout"
pass "request live prints exact REQUEST_SENT single line, zero verdict words"

set +e
env PATH="${VENV_PREFIX}/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-3 --scope s --acceptance a >"${TMP}/o3" 2>"${TMP}/e3"
rc=$?; set -e
[ "$rc" -eq 1 ] && [ ! -s "${TMP}/o3" ] || fail "test 3"
assert_no_verdict_words "$(cat "${TMP}/o3")$(cat "${TMP}/e3")" "test 3"
pass "request missing herdr exits 1, zero verdict words"

SENT4="${TMP}/sent4"; make_herdr "${TMP}/h4" 2 "leak 확인됨 확인 안 됨 관측 불가" "$SENT4"
set +e
env PATH="${TMP}/h4:${VENV_PREFIX}/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-4 --scope s --acceptance a >"${TMP}/o4" 2>"${TMP}/e4"
rc=$?; set -e
[ "$rc" -eq 1 ] && [ ! -s "${TMP}/o4" ] || fail "test 4"
assert_no_verdict_words "$(cat "${TMP}/o4")$(cat "${TMP}/e4")" "test 4"
grep -q "herdr_exit=2" "${TMP}/e4" || fail "test 4 missing herdr_exit"
pass "request masks raw herdr failure output (exit 1, zero verdict words)"

SENT5="${TMP}/sent5"; make_herdr "${TMP}/h5" 0 "ok" "$SENT5"
for bad in "--pr --dry-run --scope s --acceptance a" "--pr 256 --scope s --acceptance --dry-run"; do
  set +e
  # shellcheck disable=SC2086
  env PATH="${TMP}/h5:${VENV_PREFIX}/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --head "$HEAD_A" $bad >/dev/null 2>"${TMP}/e5"
  rc=$?; set -e
  [ "$rc" -eq 2 ] && [ ! -e "$SENT5" ] || fail "test 5 ($bad)"
  assert_no_verdict_words "$(cat "${TMP}/e5")" "test 5"
done
pass "request rejects option-like flag values without invoking herdr (exit 2)"

SENT6="${TMP}/sent6"; make_herdr "${TMP}/h6" 0 "ok" "$SENT6"
for args in "--pr 256 --head ${HEAD_A} --request-id bad! --scope s --acceptance a" "--pr 256 --head 1111111 --scope s --acceptance a" "--pr abc --head ${HEAD_A} --scope s --acceptance a"; do
  set +e
  # shellcheck disable=SC2086
  env PATH="${TMP}/h6:${VENV_PREFIX}/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli $args >/dev/null 2>"${TMP}/e6"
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

# Extra positional arguments must not appear in diagnostics, even after --.
SENT_EXTRA="${TMP}/sent-extra"; make_herdr "${TMP}/h-extra" 0 "ok" "$SENT_EXTRA"
for mode in normal end_opts; do
  set -- 256 scope accept '확인됨'
  if [ "$mode" = end_opts ]; then set -- -- "$@"; fi
  rc=0
  env PATH="${TMP}/h-extra:${VENV_PREFIX}/usr/bin:/bin" "$REQ" "$@" >"${TMP}/extra" 2>&1 || rc=$?
  [ "$rc" -eq 2 ] && [ ! -e "$SENT_EXTRA" ] || fail "extra positional ($mode) exit=$rc"
  assert_no_verdict_words "$(cat "${TMP}/extra")" "extra positional ($mode)"
done
pass "request rejects extra arguments before and after -- without echo or send"

# 7b. --help/-h is usage, distinct from delivery success (exit 2, no send).
SENT8="${TMP}/sent8"; make_herdr "${TMP}/h8" 0 "ok" "$SENT8"
for flag in --help -h; do
  set +e
  env PATH="${TMP}/h8:${VENV_PREFIX}/usr/bin:/bin" "$REQ" "$flag" >"${TMP}/o8" 2>"${TMP}/e8"
  rc=$?; set -e
  [ "$rc" -eq 2 ] && [ ! -e "$SENT8" ] || fail "test 7b ($flag) exit=$rc"
  assert_no_verdict_words "$(cat "${TMP}/o8")$(cat "${TMP}/e8")" "test 7b ($flag)"
done
pass "request --help/-h exits 2 without sending or emitting verdict words"

# --- verify receipt tests (8-25) ---
B_OK="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
R_OK="[$(review_json 101 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_OK")]"
make_gh_fixture "${TMP}/g8" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK"
env PATH="${TMP}/g8:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" >/dev/null || fail "test 8"
pass "verify valid current-head/base GO receipt on main with gate JSON at ref=base_sha exits 0"

B_BLK="$(receipt_body BLOCKED "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" "$F_OPEN" '[]')"
R_BLK="[$(review_json 102 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_BLK")]"
make_gh_fixture "${TMP}/g9" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_BLK"
set +e; env PATH="${TMP}/g9:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 3 ] || fail "test 9 exit=$rc want 3"
pass "verify current BLOCKED receipt exits 3"

B_GO_B="$(receipt_body GO "$HEAD_B" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
R10="[$(review_json 103 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_BLK"),$(review_json 104 COMMENTED "$HEAD_B" review-bot 2026-12-23T10:05:00Z "$B_GO_B")]"
make_gh_fixture "${TMP}/g10" "$HEAD_B" main "$BASE_A" "$POLICY_JSON" "$R10"
set +e; env PATH="${TMP}/g10:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 3 ] || fail "test 10 exit=$rc want 3"
pass "verify open blocking finding persists across later empty GO (exit 3)"

B_RES="$(receipt_body GO "$HEAD_B" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" "$F_RES" '[]')"
R11="[$(review_json 105 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_BLK"),$(review_json 106 COMMENTED "$HEAD_B" review-bot 2026-12-23T10:05:00Z "$B_RES")]"
make_gh_fixture "${TMP}/g11" "$HEAD_B" main "$BASE_A" "$POLICY_JSON" "$R11"
env PATH="${TMP}/g11:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null || fail "test 11"
pass "verify explicit resolved finding with evidence refs clears blocker (exit 0)"

make_gh_fixture "${TMP}/g12" "$HEAD_B" main "$BASE_A" "$POLICY_JSON" "$R_OK"
set +e; env PATH="${TMP}/g12:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 12 exit=$rc want 1"
pass "verify rejects stale caller --head and stale receipt head (exit 1)"

make_gh_fixture "${TMP}/g13" "$HEAD_A" main "$BASE_B" "$POLICY_JSON" "$R_OK"
set +e; env PATH="${TMP}/g13:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 13 exit=$rc want 1"
pass "verify rejects base_sha mismatch (exit 1)"

make_gh_fixture "${TMP}/g14" "$HEAD_A" main "$BASE_A" "$POLICY_DEV_ONLY" "$R_OK"
set +e; env PATH="${TMP}/g14:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 14 exit=$rc want 1"
pass "verify rejects PR base_ref not in allowed_base_branches (exit 1)"

make_gh_fixture "${TMP}/g15a" "$HEAD_A" main "$BASE_A" "$POLICY_EMPTY_RECORDERS" "$R_OK"
make_gh_fixture "${TMP}/g15b" "$HEAD_A" main "$BASE_A" "$POLICY_BAD_SCHEMA" "$R_OK"
make_gh_fixture "${TMP}/g15c" "$HEAD_A" main "$BASE_A" "$POLICY_POLICY_NONE" "$R_OK"
make_gh_fixture "${TMP}/g15d" "$HEAD_A" main "$BASE_A" "{not-json" "$R_OK"
for gd in g15a g15b g15c g15d; do
  set +e; env PATH="${TMP}/${gd}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
  [ "$rc" -eq 1 ] || fail "test 15 (${gd}) exit=$rc want 1"
done
pass "verify fails closed on empty allowed_recorders, bad schema, policy=none, and invalid JSON (exit 1)"

B_NULL_IMP="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 __NULL__ https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
B_NULL_REF="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 __NULL__ imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
make_gh_fixture "${TMP}/g16a" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 107 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_NULL_IMP")]"
make_gh_fixture "${TMP}/g16b" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 108 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_NULL_REF")]"
set +e; env PATH="${TMP}/g16a:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc1=$?; set -e
set +e; env PATH="${TMP}/g16b:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc2=$?; set -e
[ "$rc1" -eq 1 ] && [ "$rc2" -eq 1 ] || fail "test 16 rc1=$rc1 rc2=$rc2"
pass "verify rejects JSON null in implementer.id and reviewer.run_ref (exit 1)"

B_SAME_ID="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot same-id https://example.test/rev-1 same-id https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
B_SAME_REF="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/same imp-1 https://example.test/same true "$EV_OK" '[]' '[]')"
B_FALSE="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 false "$EV_OK" '[]' '[]')"
make_gh_fixture "${TMP}/g17a" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 109 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_SAME_ID")]"
make_gh_fixture "${TMP}/g17b" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 110 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_SAME_REF")]"
make_gh_fixture "${TMP}/g17c" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 111 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_FALSE")]"
set +e; env PATH="${TMP}/g17a:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; r1=$?; set -e
set +e; env PATH="${TMP}/g17b:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; r2=$?; set -e
set +e; env PATH="${TMP}/g17c:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; r3=$?; set -e
[ "$r1" -eq 1 ] && [ "$r2" -eq 1 ] && [ "$r3" -eq 1 ] || fail "test 17 r1=$r1 r2=$r2 r3=$r3"
pass "verify independently rejects same ID, same run_ref, and independent=false"

for bad_url in "https://bad host.example/pr/1" "https://bad..test/pr/1" "https://ok.test:abc/pr/1" "https://./pr/1"; do
  B_BAD_URL="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "[\"${bad_url}\"]" '[]' '[]')"
  rm -rf "${TMP}/g18"
  make_gh_fixture "${TMP}/g18" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 112 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_BAD_URL")]"
  set +e; env PATH="${TMP}/g18:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
  [ "$rc" -eq 1 ] || fail "test 18 (${bad_url}) exit=$rc want 1"
done
pass "verify rejects malformed HTTPS URLs (space, empty label, bad port, dot host)"

# 18b. Same GitHub account (pr_author == recorder) with distinct reviewer/implementer run IDs is allowed (exit 0)
make_gh_fixture "${TMP}/g18b" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "ok" "${TMP}/g18b/merge.log" "review-bot"
env PATH="${TMP}/g18b:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null || fail "test 18b expected exit 0"
pass "verify allows same GitHub account when reviewer/implementer run IDs and run_refs are distinct (exit 0)"

make_gh_fixture "${TMP}/g19a" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "404"
make_gh_fixture "${TMP}/g19b" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "500"
set +e; env PATH="${TMP}/g19a:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >"${TMP}/e19a" 2>&1; rc404=$?; set -e
set +e; env PATH="${TMP}/g19b:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >"${TMP}/e19b" 2>&1; rc500=$?; set -e
[ "$rc404" -eq 1 ] && [ "$rc500" -eq 1 ] || fail "test 19 rc404=$rc404 rc500=$rc500"
grep -q "reason=review_policy_invalid" "${TMP}/e19a" || fail "test 19a policy missing reason: $(cat "${TMP}/e19a")"
grep -q "reason=review_evidence_unavailable" "${TMP}/e19b" || fail "test 19b API failure reason: $(cat "${TMP}/e19b")"
pass "verify distinguishes missing gate policy vs unreadable API response (exit 1)"

B_SUP="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[113]')"
make_gh_fixture "${TMP}/g20a" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 113 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z '<!-- gira:independent-review/v1 --> {"bad":true}')]"
set +e; env PATH="${TMP}/g20a:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "test 20a exit=$rc want 1"
make_gh_fixture "${TMP}/g20b" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 113 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z '<!-- gira:independent-review/v1 --> {"bad":true}'),$(review_json 114 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:05:00Z "$B_SUP")]"
env PATH="${TMP}/g20b:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null || fail "test 20b"
pass "verify malformed receipt blocks until explicitly superseded by same recorder"

B_UNTRUSTED="$(receipt_body GO "$HEAD_A" main "$BASE_A" outsider rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
make_gh_fixture "${TMP}/g21" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 115 COMMENTED "$HEAD_A" outsider 2026-12-23T10:00:00Z "$B_UNTRUSTED")]"
set +e; env PATH="${TMP}/g21:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >"${TMP}/e21" 2>&1; rc=$?; set -e
[ "$rc" -eq 1 ] && grep -q "reason=review_required_but_absent" "${TMP}/e21" || fail "test 21 exit=$rc want 1 with reason=review_required_but_absent"
pass "verify ignores untrusted recorder and reports review_required_but_absent (exit 1)"

R22="[$(review_json 116 CHANGES_REQUESTED "$HEAD_A" reviewer-x 2026-12-23T10:01:00Z 'needs fix'),$(review_json 117 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:02:00Z "$B_OK")]"
make_gh_fixture "${TMP}/g22" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R22"
set +e; env PATH="${TMP}/g22:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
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

# --- merge wrapper tests (24-31) ---
MLOG_OK="${TMP}/m24.log"
make_gh_fixture "${TMP}/g24" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "ok" "$MLOG_OK"
env PATH="${TMP}/g24:${VENV_PREFIX}/usr/bin:/bin" "$MRG" --repo StatPan/datapan-cli --pr 256 >/dev/null || fail "test 24"
[ ! -e "$MLOG_OK" ] || fail "test 24 direct gh pr merge path invoked"
grep -Fxq "ticket finish 255 --repo StatPan/datapan-cli --expect-head ${HEAD_A} --apply" "${TMP}/g24/gira.log" || fail "test 24 gira delegation mismatch: $(cat "${TMP}/g24/gira.log")"
pass "merge wrapper re-verifies then delegates to gira ticket finish --expect-head --apply without direct gh pr merge"

MLOG_BLK="${TMP}/m25.log"
make_gh_fixture "${TMP}/g25" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_BLK" "ok" "$MLOG_BLK"
set +e; env PATH="${TMP}/g25:${VENV_PREFIX}/usr/bin:/bin" "$MRG" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 3 ] && [ ! -e "$MLOG_BLK" ] && [ ! -e "${TMP}/g25/gira.log" ] || fail "test 25 rc=$rc"
pass "merge wrapper blocks on BLOCKED receipt without direct merge or gira delegation (exit 3)"

set +e; "$MRG" --help >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 2 ] || fail "test 26 exit=$rc want 2"
pass "merge wrapper --help exits 2"

make_gh_fixture "${TMP}/g27" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK"
env PATH="${TMP}/g27:${VENV_PREFIX}/usr/bin:/bin" "$MRG" --repo StatPan/datapan-cli --pr 256 --dry-run >/dev/null || fail "test 27"
grep -Fxq "ticket finish 255 --repo StatPan/datapan-cli --expect-head ${HEAD_A} --dry-run" "${TMP}/g27/gira.log" || fail "test 27 gira dry-run delegation mismatch: $(cat "${TMP}/g27/gira.log")"
[ ! -e "${TMP}/g27/merge.log" ] || fail "test 27 direct gh pr merge invoked"
pass "merge wrapper --dry-run delegates gira ticket finish --dry-run without direct merge"

AMBIG_CLOSING='{"closingIssuesReferences":[{"number":255,"repository":{"name":"datapan-cli","owner":{"login":"StatPan"}}},{"number":256,"repository":{"name":"datapan-cli","owner":{"login":"StatPan"}}}]}'
make_gh_fixture "${TMP}/g28" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "ok" "${TMP}/g28/merge.log" "pr-author" "$BASE_A" "$POLICY_JSON" "" "$AMBIG_CLOSING"
set +e; env PATH="${TMP}/g28:${VENV_PREFIX}/usr/bin:/bin" "$MRG" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 1 ] && [ ! -e "${TMP}/g28/gira.log" ] || fail "test 28 rc=$rc"
pass "merge wrapper refuses ambiguous closing issue references without gira delegation (exit 1)"

EMPTY_CLOSING='{"closingIssuesReferences":[]}'
make_gh_fixture "${TMP}/g29" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "ok" "${TMP}/g29/merge.log" "pr-author" "$BASE_A" "$POLICY_JSON" "" "$EMPTY_CLOSING"
set +e; env PATH="${TMP}/g29:${VENV_PREFIX}/usr/bin:/bin" "$MRG" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 1 ] && [ ! -e "${TMP}/g29/gira.log" ] || fail "test 29 rc=$rc"
pass "merge wrapper refuses missing closing issue reference without gira delegation (exit 1)"

WRONG_REPO_CLOSING='{"closingIssuesReferences":[{"number":255,"repository":{"name":"gira","owner":{"login":"StatPan"}}}]}'
make_gh_fixture "${TMP}/g30" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "ok" "${TMP}/g30/merge.log" "pr-author" "$BASE_A" "$POLICY_JSON" "" "$WRONG_REPO_CLOSING"
set +e; env PATH="${TMP}/g30:${VENV_PREFIX}/usr/bin:/bin" "$MRG" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 1 ] && [ ! -e "${TMP}/g30/gira.log" ] || fail "test 30 rc=$rc"
pass "merge wrapper refuses closing reference from another repository (exit 1)"

make_gh_fixture "${TMP}/g31" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK"
cat > "${TMP}/g31/gira" <<EOF
#!/bin/sh
printf '%s\n' "\$*" >> "${TMP}/g31/gira.log"
exit 5
EOF
chmod +x "${TMP}/g31/gira"
mkdir -p "${TMP}/g31tmp"
set +e; env TMPDIR="${TMP}/g31tmp" PATH="${TMP}/g31:${VENV_PREFIX}/usr/bin:/bin" "$MRG" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>&1; rc=$?; set -e
[ "$rc" -eq 5 ] && [ -z "$(ls -A "${TMP}/g31tmp")" ] || fail "test 31 rc=$rc leftover=$(ls -A "${TMP}/g31tmp")"
pass "merge wrapper returns gira exit code and cleans temporary directory on failure"

# --- behavioral acceptance-evidence & falsification tests (32-37) ---
ACC_VALID='[{"criterion":"c1","command":"cmd","observed_output":"ok","status":"met","environment":"real"}]'
ACC_UNMET='[{"criterion":"c1","command":"cmd","observed_output":"fail","status":"미충족","environment":"real"}]'
ACC_NO_OUT='[{"criterion":"c1","command":"cmd","observed_output":"","status":"met","environment":"real"}]'
ACC_SUB_NO_SCOPE='[{"criterion":"c1","command":"cmd","observed_output":"ok","status":"met","environment":"substitute"}]'
ACC_SUB_OK='[{"criterion":"c1","command":"cmd","observed_output":"ok","status":"충족","environment":"대체","scope_note":"offline mock only"}]'
FALS_OK='{"if_wrong_signal":"exit!=0","observed":"exit=0"}'
EB_OK="$(evidence_body "$HEAD_A" main "$BASE_A" "$ACC_VALID" "$FALS_OK")"

run_ev_case() {
  name="$1"; acc="$2"; fals="$3"; want="$4"
  body="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
  ebody="$(evidence_body "$HEAD_A" main "$BASE_A" "$acc" "$fals")"
  comments="[$(comment_json 9001 review-bot "$EV_URL" "$ebody")]"
  dir="${TMP}/ev_${PASS}"
  rm -rf "$dir"
  make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 201 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$body")]" "ok" "${dir}/merge.log" "pr-author" "$BASE_A" "$POLICY_JSON" "$comments"
  set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
  [ "$rc" -eq "$want" ] || fail "${name}: exit=${rc}, want ${want}"
  pass "${name}"
}

run_ev_case "GO with empty acceptance_evidence exits 3" '[]' "$FALS_OK" 3
run_ev_case "GO with unmet (미충족) criterion exits 3" "$ACC_UNMET" "$FALS_OK" 3
run_ev_case "GO with empty observed_output exits 3" "$ACC_NO_OUT" "$FALS_OK" 3
run_ev_case "GO with substitute env missing scope_note exits 3" "$ACC_SUB_NO_SCOPE" "$FALS_OK" 3
run_ev_case "GO with missing falsification exits 3" "$ACC_VALID" "__OMIT__" 3
run_ev_case "GO with substitute env + scope_note + falsification exits 0" "$ACC_SUB_OK" "$FALS_OK" 0

# --- gira-compatible standard receipt & evidence comment binding tests ---
B_EXT="$(receipt_with_extended_fields "$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]')")"
dir="${TMP}/ev_inline"
rm -rf "$dir"
make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 202 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_EXT")]"
set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
[ "$rc" -eq 1 ] || fail "inline extended fields exit=$rc want 1"
pass "verify rejects acceptance_evidence/falsification/code_notes inside receipt as gira unknown fields (exit 1)"

run_binding_case() {
  name="$1"; evidence_refs="$2"; comments="$3"; want="$4"
  body="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$evidence_refs" '[]' '[]')"
  dir="${TMP}/bind_${PASS}"
  rm -rf "$dir"
  make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 301 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$body")]" "ok" "${dir}/merge.log" "pr-author" "$BASE_A" "$POLICY_JSON" "$comments"
  set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null; rc=$?; set -e
  [ "$rc" -eq "$want" ] || fail "${name}: exit=${rc}, want ${want}"
  pass "${name}"
}

CHECK_PREFIXED="## Check

${EB_OK}

Context:
- Ticket: #255
- Status: In review
- Linked PR: #256
- Blockers: none
- Next: finish"
run_binding_case "GO accepts gira ticket note --kind check prefixed evidence comment (exit 0)" "$EV_OK" "[$(comment_json 9001 review-bot "$EV_URL" "$CHECK_PREFIXED")]" 0
GENERAL_URL='https://github.com/StatPan/datapan-cli/pull/256#issuecomment-9002'
MULTI_REFS="[\"${EV_URL}\",\"${GENERAL_URL}\",\"https://github.com/StatPan/datapan-cli/pull/256\"]"
MULTI_COMMENTS="[$(comment_json 9001 review-bot "$EV_URL" "$EB_OK"),$(comment_json 9002 implementer "$GENERAL_URL" "ordinary review notes")]"
run_binding_case "GO accepts structured evidence plus ordinary comment and PR URL refs (exit 0)" "$MULTI_REFS" "$MULTI_COMMENTS" 0
run_binding_case "GO rejects ordinary comment link without structured evidence exits 3" "$EV_OK" "[$(comment_json 9001 review-bot "$EV_URL" "ordinary notes")]" 3
run_binding_case "GO without PR comment URL in evidence_refs exits 3" '["https://github.com/StatPan/datapan-cli/pull/256"]' "[$(comment_json 9001 review-bot "$EV_URL" "$EB_OK")]" 3
run_binding_case "GO with missing structured evidence comment exits 3" "$EV_OK" '[]' 3
run_binding_case "GO with evidence comment from untrusted author exits 3" "$EV_OK" "[$(comment_json 9001 outsider "$EV_URL" "$EB_OK")]" 3
WRONG_URL='https://github.com/StatPan/datapan-cli/pull/999#issuecomment-9001'
run_binding_case "GO with evidence comment html_url for another PR exits 3" "$EV_OK" "[$(comment_json 9001 review-bot "$WRONG_URL" "$EB_OK")]" 3
run_binding_case "GO with evidence_ref PR comment URL for another PR exits 3" "[\"${WRONG_URL}\"]" "[$(comment_json 9001 review-bot "$WRONG_URL" "$EB_OK")]" 3
EB_WRONG_HEAD="$(evidence_body "$HEAD_B" main "$BASE_A" "$ACC_VALID" "$FALS_OK")"
run_binding_case "GO with evidence head_sha mismatch exits 3" "$EV_OK" "[$(comment_json 9001 review-bot "$EV_URL" "$EB_WRONG_HEAD")]" 3
EB_WRONG_BASE="$(evidence_body "$HEAD_A" main "$BASE_B" "$ACC_VALID" "$FALS_OK")"
run_binding_case "GO with evidence base_sha mismatch exits 3" "$EV_OK" "[$(comment_json 9001 review-bot "$EV_URL" "$EB_WRONG_BASE")]" 3
EB_WRONG_REF="$(evidence_body "$HEAD_A" dev "$BASE_A" "$ACC_VALID" "$FALS_OK")"
run_binding_case "GO with evidence base_ref mismatch exits 3" "$EV_OK" "[$(comment_json 9001 review-bot "$EV_URL" "$EB_WRONG_REF")]" 3
EB_WRONG_REPO="$(evidence_body "$HEAD_A" main "$BASE_A" "$ACC_VALID" "$FALS_OK" "__OMIT__" "StatPan/other" 256)"
run_binding_case "GO with evidence repository mismatch exits 3" "$EV_OK" "[$(comment_json 9001 review-bot "$EV_URL" "$EB_WRONG_REPO")]" 3
EB_WRONG_PR="$(evidence_body "$HEAD_A" main "$BASE_A" "$ACC_VALID" "$FALS_OK" "__OMIT__" "StatPan/datapan-cli" 999)"
run_binding_case "GO with evidence pull_request mismatch exits 3" "$EV_OK" "[$(comment_json 9001 review-bot "$EV_URL" "$EB_WRONG_PR")]" 3
run_binding_case "GO with evidence comment missing marker exits 3" "$EV_OK" "[$(comment_json 9001 review-bot "$EV_URL" "plain body")]" 3
EB_BAD_SCHEMA="$(evidence_body "$HEAD_A" main "$BASE_A" "$ACC_VALID" "$FALS_OK" "__OMIT__" "StatPan/datapan-cli" 256 "gira-independent-review-evidence/v0")"
run_binding_case "GO with unsupported evidence schema exits 3" "$EV_OK" "[$(comment_json 9001 review-bot "$EV_URL" "$EB_BAD_SCHEMA")]" 3
run_binding_case "GO with trailing data after evidence JSON exits 3" "$EV_OK" "[$(comment_json 9001 review-bot "$EV_URL" "${EB_OK}
extra")]" 3

# --- B1 strict JSON duplicate/non-ASCII key tests ---
# Each helper injects a duplicate key whose last value would otherwise pass a
# naive json.loads (last-wins) verifier, proving strict rejection.
raw_receipt_dup_top() {
  python3 - "$1" "$2" "$3" <<'PY'
import json, sys
body, key, first_json = sys.argv[1:4]
marker = "<!-- gira:independent-review/v1 -->"
raw = body.strip()[len(marker):].strip()
obj = json.loads(raw)
needle = json.dumps(key) + ": " + json.dumps(obj[key])
replacement = json.dumps(key) + ": " + first_json + ", " + needle
assert needle in raw
print(marker + "\n" + raw.replace(needle, replacement, 1))
PY
}

run_body_case() {
  name="$1"; body="$2"; want="$3"; reason="${4-}"
  dir="${TMP}/b1_${PASS}"
  rm -rf "$dir"
  make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 401 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$body")]" "ok" "${dir}/merge.log" "pr-author" "$BASE_A" "$POLICY_JSON" ""
  set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >"${dir}/out" 2>&1; rc=$?; set -e
  [ "$rc" -eq "$want" ] || fail "${name}: exit=$rc want=$want out=$(cat "${dir}/out")"
  if [ -n "$reason" ]; then
    grep -q "$reason" "${dir}/out" || fail "${name}: missing ${reason}: $(cat "${dir}/out")"
  fi
  pass "${name}"
}

B_DUP_TOP="$(raw_receipt_dup_top "$B_OK" head_sha "\"$HEAD_B\"")"
run_body_case "receipt top-level duplicate head_sha rejected (exit 1)" "$B_DUP_TOP" 1 "reason=recorded_review_invalid"
CASE_DUP="$(python3 - "$B_OK" <<'PY'
import sys
marker="<!-- gira:independent-review/v1 -->"
raw=sys.argv[1].strip()[len(marker):].strip()
raw=raw.replace('"reviewer":', '"HEAD_SHA": "2222222222222222222222222222222222222222", "reviewer":', 1)
print(marker+"\n"+raw)
PY
)"
run_body_case "receipt case-folded duplicate key rejected (exit 1)" "$CASE_DUP" 1 "reason=recorded_review_invalid"
B_DUP_NESTED="$(python3 - "$B_OK" <<'PY'
import json,sys
marker="<!-- gira:independent-review/v1 -->"
raw=sys.argv[1].strip()[len(marker):].strip()
needle='"id": "rev-1"'
assert needle in raw
raw=raw.replace(needle, '"id": "dup-first", '+needle, 1)
print(marker+"\n"+raw)
PY
)"
run_body_case "receipt nested duplicate reviewer.id rejected (exit 1)" "$B_DUP_NESTED" 1 "reason=recorded_review_invalid"
B_DUP_HIDDEN="$(python3 - "$B_OK" <<'PY'
import sys
marker="<!-- gira:independent-review/v1 -->"
raw=sys.argv[1].strip()[len(marker):].strip()
needle='"findings": []'
assert needle in raw
raw=raw.replace(needle, '"findings": [{"id":"f1","severity":"blocking","severity":"non_blocking","status":"open","summary":"hidden blocker"}]', 1)
print(marker+"\n"+raw)
PY
)"
run_body_case "receipt duplicate finding severity cannot hide blocking finding (exit 1)" "$B_DUP_HIDDEN" 1 "reason=recorded_review_invalid"
B_NONASCII="$(python3 - "$B_OK" <<'PY'
import sys
marker="<!-- gira:independent-review/v1 -->"
raw=sys.argv[1].strip()[len(marker):].strip()
raw=raw.replace('"reviewer":', '"revïewer": "x", "reviewer":', 1)
print(marker+"\n"+raw)
PY
)"
run_body_case "receipt non-ASCII key rejected (exit 1)" "$B_NONASCII" 1 "reason=recorded_review_invalid"

# Evidence comment duplicates/non-ASCII keys
run_evidence_raw_case() {
  name="$1"; raw_evidence="$2"; want="$3"; reason="${4-}"
  body="$(receipt_body GO "$HEAD_A" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
  dir="${TMP}/b1e_${PASS}"
  rm -rf "$dir"
  comments="[$(comment_json 9001 review-bot "$EV_URL" "$raw_evidence")]"
  make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 402 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$body")]" "ok" "${dir}/merge.log" "pr-author" "$BASE_A" "$POLICY_JSON" "$comments"
  set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >"${dir}/out" 2>&1; rc=$?; set -e
  [ "$rc" -eq "$want" ] || fail "${name}: exit=$rc want=$want out=$(cat "${dir}/out")"
  if [ -n "$reason" ]; then
    grep -q "$reason" "${dir}/out" || fail "${name}: missing ${reason}: $(cat "${dir}/out")"
  fi
  pass "${name}"
}

EB_DUP_TOP="$(python3 - "$EB_OK" <<'PY'
import sys
marker="<!-- gira:independent-review-evidence/v1 -->"
raw=sys.argv[1].strip()[len(marker):].strip()
needle='"head_sha": "1111111111111111111111111111111111111111"'
assert needle in raw
raw=raw.replace(needle, '"head_sha": "2222222222222222222222222222222222222222", '+needle, 1)
print(marker+"\n"+raw)
PY
)"
run_evidence_raw_case "structured evidence top-level duplicate head_sha rejected (exit 3)" "$EB_DUP_TOP" 3 "structured evidence PR comment invalid"
EB_DUP_FALS="$(python3 - "$EB_OK" <<'PY'
import json,sys
marker="<!-- gira:independent-review-evidence/v1 -->"
obj=json.loads(sys.argv[1].strip()[len(marker):].strip())
fals=json.dumps(obj["falsification"])
fals_dup=fals[:-1] + ', "observed": "dup-first"}'
obj["falsification"]="__RAW__"
print(marker+"\n"+json.dumps(obj).replace('"falsification": "__RAW__"', '"falsification": '+fals_dup))
PY
)"
run_evidence_raw_case "structured evidence nested duplicate falsification.observed rejected (exit 3)" "$EB_DUP_FALS" 3 "structured evidence PR comment invalid"
EB_DUP_HIDDEN="$(python3 - "$EB_OK" <<'PY'
import json,sys
marker="<!-- gira:independent-review-evidence/v1 -->"
raw=sys.argv[1].strip()[len(marker):].strip()
obj=json.loads(raw)
acc=obj["acceptance_evidence"]
raw_acc=json.dumps(acc)
# duplicate status inside first criterion: first unmet then met would pass naive last-wins
old='"status": "met"'
assert old in raw_acc
raw_acc=raw_acc.replace(old, '"status": "unmet", '+old, 1)
print(marker+"\n"+json.dumps(obj).replace(json.dumps(acc), raw_acc))
PY
)"
run_evidence_raw_case "structured evidence duplicate acceptance status rejected (exit 3)" "$EB_DUP_HIDDEN" 3 "structured evidence PR comment invalid"
EB_NONASCII="$(python3 - "$EB_OK" <<'PY'
import sys
marker="<!-- gira:independent-review-evidence/v1 -->"
raw=sys.argv[1].strip()[len(marker):].strip()
raw=raw.replace('"falsification":', '"falsificatïon": {}, "falsification":', 1)
print(marker+"\n"+raw)
PY
)"
run_evidence_raw_case "structured evidence non-ASCII key rejected (exit 3)" "$EB_NONASCII" 3 "non-ASCII JSON key"

# Base gate policy duplicate/non-ASCII keys
run_policy_raw_case() {
  name="$1"; policy="$2"; want="$3"; reason="$4"
  dir="${TMP}/b1p_${PASS}"
  rm -rf "$dir"
  make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$policy" "$R_OK" "ok" "${dir}/merge.log" "pr-author" "$BASE_A" "$policy" ""
  set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >"${dir}/out" 2>&1; rc=$?; set -e
  [ "$rc" -eq "$want" ] || fail "${name}: exit=$rc want=$want out=$(cat "${dir}/out")"
  grep -q "$reason" "${dir}/out" || fail "${name}: missing ${reason}: $(cat "${dir}/out")"
  pass "${name}"
}
POL_DUP_TOP='{"schema_version":"independent-review-gate/v1","policy":"required_or_recorded_independent","allowed_recorders":["review-bot"],"allowed_recorders":["review-bot"],"allowed_base_branches":["main"]}'
run_policy_raw_case "base gate policy duplicate top-level key rejected (exit 1)" "$POL_DUP_TOP" 1 "review_policy_invalid"
POL_DUP_CASE='{"schema_version":"independent-review-gate/v1","policy":"required_or_recorded_independent","allowed_recorders":["review-bot"],"ALLOWED_RECORDERS":["review-bot"],"allowed_base_branches":["main"]}'
run_policy_raw_case "base gate policy case-folded duplicate key rejected (exit 1)" "$POL_DUP_CASE" 1 "review_policy_invalid"
POL_DUP_NESTED='{"schema_version":"independent-review-gate/v1","policy":"required_or_recorded_independent","allowed_recorders":["review-bot"],"allowed_base_branches":["main"],"extra":{"a":1,"a":2}}'
run_policy_raw_case "base gate policy nested duplicate key rejected (exit 1)" "$POL_DUP_NESTED" 1 "review_policy_invalid"
POL_NONASCII='{"schema_version":"independent-review-gate/v1","policy":"required_or_recorded_independent","allowed_recorders":["review-bot"],"allowed_base_branches":["main"],"pölîcy":"x"}'
run_policy_raw_case "base gate policy non-ASCII key rejected (exit 1)" "$POL_NONASCII" 1 "non-ASCII JSON key"

# --- B2 RFC3339Nano submitted_at strictness tests ---
make_gh_fixture "${TMP}/b2ok" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 151 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00.123456789+09:00 "$B_OK")]"
env PATH="${TMP}/b2ok:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null || fail "B2 valid fractional offset timestamp"
pass "submitted_at accepts valid RFC3339Nano fractional offset timestamp (exit 0)"
for ts in '2026-12-23T10:00:00+0000' '2026-12-23 10:00:00Z' '2026-12-23T10:00:00z' '2026-12-23T10:00:00'; do
  dir="${TMP}/b2_${PASS}"
  rm -rf "$dir"
  make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 152 COMMENTED "$HEAD_A" review-bot "$ts" "$B_OK")]"
  set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >"${dir}/out" 2>&1; rc=$?; set -e
  [ "$rc" -eq 1 ] || fail "B2 invalid timestamp ${ts}: exit=$rc want 1 out=$(cat "${dir}/out")"
  grep -q "reason=review_evidence_unavailable" "${dir}/out" && grep -q "invalid submitted_at" "${dir}/out" || fail "B2 invalid timestamp ${ts}: $(cat "${dir}/out")"
  pass "submitted_at rejects invalid timestamp ${ts} (exit 1)"
done

# --- base .gira/config.yaml policy classification tests ---
classify_case() {
  name="$1"; mode="$2"; want_reason="$3"; extra=''
  dir="${TMP}/cfg_${PASS}"
  rm -rf "$dir"
  make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_EMPTY" "ok" "${dir}/merge.log" "pr-author" "$BASE_A" "$POLICY_JSON" "[]" "" "$mode"
  set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >"${dir}/out" 2>&1; rc=$?; set -e
  [ "$rc" -eq 1 ] || fail "${name}: exit=$rc want 1 out=$(cat "${dir}/out")"
  grep -q "reason=${want_reason}" "${dir}/out" || fail "${name}: want reason=${want_reason} out=$(cat "${dir}/out")"
  [ -z "$extra" ] || grep -q "$extra" "${dir}/out" || fail "${name}: missing ${extra} out=$(cat "${dir}/out")"
  pass "${name}"
}
R_EMPTY='[]'
classify_case "missing base .gira/config.yaml -> review_policy_not_configured" 404 review_policy_not_configured
classify_case "base .gira/config.yaml without finish_review_policy -> review_policy_not_configured" no_policy review_policy_not_configured
classify_case "base .gira/config.yaml invalid policy value -> review_policy_invalid" invalid_policy review_policy_invalid
classify_case "base .gira/config.yaml duplicate finish_review_policy -> review_policy_invalid" duplicate_policy review_policy_invalid
classify_case "base .gira/config.yaml nested finish_review_policy -> review_policy_invalid" nested_policy review_policy_invalid
classify_case "base .gira/config.yaml invalid UTF-8 -> review_policy_invalid" bad_utf8 review_policy_invalid
classify_case "base .gira/config.yaml API 500 -> review_evidence_unavailable" 500 review_evidence_unavailable
classify_case "finish_review_policy=none unsupported -> fail closed review_policy_invalid" none review_policy_invalid "unsupported_finish_review_policy"
classify_case "finish_review_policy=required unsupported -> fail closed review_policy_invalid" required review_policy_invalid "unsupported_finish_review_policy"
for mode in none required; do
  dir="${TMP}/cfgwrap_${mode}"
  rm -rf "$dir"
  make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "ok" "${dir}/merge.log" "pr-author" "$BASE_A" "$POLICY_JSON" "[]" "" "$mode"
  set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$MRG" --repo StatPan/datapan-cli --pr 256 >"${dir}/out" 2>&1; rc=$?; set -e
  [ "$rc" -eq 1 ] && [ ! -e "${dir}/gira.log" ] && [ ! -e "${dir}/merge.log" ] || fail "wrapper unsupported ${mode}: rc=$rc $(cat "${dir}/out")"
  pass "merge wrapper fails closed without gira invocation for unsupported policy=${mode} (exit 1)"
done

# --- gira oracle fixture conformance tests (5 verdicts) ---
FIXTURE_DIR="${ROOT_DIR}/scripts/testdata/astra-review-gate"
fixture_field() {
  python3 - "$1" "$2" <<'PY'
import json, sys
obj = json.load(open(sys.argv[1], encoding="utf-8"))
parts = sys.argv[2].split(".")
for part in parts:
    obj = obj[int(part)] if isinstance(obj, list) else obj[part]
if isinstance(obj, (dict, list)):
    print(json.dumps(obj))
else:
    print(obj)
PY
}
fixture_policy() {
  python3 - "$1" <<'PY'
import json, sys
f = json.load(open(sys.argv[1], encoding="utf-8"))
rr = (f.get("review_policy") or {}).get("recorded_review") or {}
print(json.dumps({
    "schema_version": "independent-review-gate/v1",
    "policy": f["review_policy"]["value"],
    "allowed_recorders": rr.get("allowed_recorders", ["review-bot"]),
    "allowed_base_branches": rr.get("allowed_base_branches", ["main"]),
}))
PY
}
compare_fixture() {
  fix="$1"; rc="$2"; out="$3"
  python3 - "$fix" "$rc" "$out" <<'PY'
import json, sys
f = json.load(open(sys.argv[1], encoding="utf-8"))
rc = int(sys.argv[2])
out = open(sys.argv[3], encoding="utf-8").read()
ev = f["review_evidence"]
assert f["repo"] == "StatPan/datapan-cli"
assert f["schema_version"] == "work-finish-result/v1"
if ev["status"] == "independent_recorded":
    assert rc == 0, (rc, out)
    assert "확인됨" in out, out
    assert f"head={ev['head_sha']}" in out and f"base={ev['base_sha']}" in out, out
else:
    blocker = ev.get("blocker")
    assert ev["status"] == "blocked" and blocker in f["blockers"], (ev, f["blockers"])
    assert rc == 1, (rc, out)
    assert f"reason={blocker}" in out, (blocker, out)
PY
}

# 1. absent -> review_required_but_absent
fix="${FIXTURE_DIR}/absent.json"
fix_repo="$(fixture_field "$fix" repo)"; fix_pr="$(fixture_field "$fix" pr_number)"
fix_head="$(fixture_field "$fix" review_evidence.head_sha)"; fix_base="$(fixture_field "$fix" review_evidence.base_sha)"
fix_tip="$(fixture_field "$fix" review_evidence.base_tip_sha)"; fix_policy="$(fixture_policy "$fix")"
dir="${TMP}/oracle_absent"; rm -rf "$dir"
make_gh_fixture "$dir" "$fix_head" main "$fix_base" "$fix_policy" "$R_EMPTY" "ok" "${dir}/merge.log" "pr-author" "$fix_tip" "$fix_policy" "[]" "" "ok" "$fix_pr"
set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo "$fix_repo" --pr "$fix_pr" >"${dir}/out" 2>&1; rc=$?; set -e
compare_fixture "$fix" "$rc" "${dir}/out"
pass "gira oracle fixture absent.json matches mock verifier verdict (blocked/review_required_but_absent, exit 1)"

# 2. approved -> independent_recorded / 확인됨
fix="${FIXTURE_DIR}/approved.json"
fix_repo="$(fixture_field "$fix" repo)"; fix_pr="$(fixture_field "$fix" pr_number)"
fix_head="$(fixture_field "$fix" review_evidence.head_sha)"; fix_base="$(fixture_field "$fix" review_evidence.base_sha)"
fix_tip="$(fixture_field "$fix" review_evidence.base_tip_sha)"; fix_policy="$(fixture_policy "$fix")"
fix_rec="$(fixture_field "$fix" review_evidence.recorder)"
fix_rev_id="$(fixture_field "$fix" review_evidence.reviewer_id)"
fix_review_id="$(fixture_field "$fix" review_evidence.review_id)"
fix_ref="$(fixture_field "$fix" review_policy.recorded_review.allowed_base_branches.0)"
fix_url="https://github.com/${fix_repo}/pull/${fix_pr}#issuecomment-9001"
fix_eb="$(evidence_body "$fix_head" "$fix_ref" "$fix_base" "$ACC_VALID" "$FALS_OK" "__OMIT__" "$fix_repo" "$fix_pr")"
fix_body="$(receipt_body GO "$fix_head" "$fix_ref" "$fix_base" "$fix_rec" "$fix_rev_id" https://example.test/rev-1 imp-1 https://example.test/imp-1 true '["'"${fix_url}"'"]' '[]' '[]' "$fix_pr")"
dir="${TMP}/oracle_approved"; rm -rf "$dir"
comments="[$(comment_json 9001 "$fix_rec" "$fix_url" "$fix_eb")]"
make_gh_fixture "$dir" "$fix_head" "$fix_ref" "$fix_base" "$fix_policy" "[$(review_json "$fix_review_id" COMMENTED "$fix_head" "$fix_rec" 2026-12-23T10:00:00Z "$fix_body")]" "ok" "${dir}/merge.log" "pr-author" "$fix_tip" "$fix_policy" "$comments" "" "ok" "$fix_pr"
set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo "$fix_repo" --pr "$fix_pr" >"${dir}/out" 2>&1; rc=$?; set -e
compare_fixture "$fix" "$rc" "${dir}/out"
pass "gira oracle fixture approved.json matches mock verifier verdict (independent_recorded/확인됨, exit 0)"

# 3. stale_base -> review_policy_stale_base (stale wins over gate/config errors)
fix="${FIXTURE_DIR}/stale_base.json"
fix_repo="$(fixture_field "$fix" repo)"; fix_pr="$(fixture_field "$fix" pr_number)"
fix_head="$(fixture_field "$fix" review_evidence.head_sha)"; fix_base="$(fixture_field "$fix" review_evidence.base_sha)"
fix_tip="$(fixture_field "$fix" review_evidence.base_tip_sha)"; fix_policy="$(fixture_policy "$fix")"
dir="${TMP}/oracle_stale"; rm -rf "$dir"
make_gh_fixture "$dir" "$fix_head" main "$fix_base" "$fix_policy" "$R_EMPTY" "404" "${dir}/merge.log" "pr-author" "$fix_tip" "$fix_policy" "[]" "" "ok" "$fix_pr"
set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo "$fix_repo" --pr "$fix_pr" >"${dir}/out" 2>&1; rc=$?; set -e
compare_fixture "$fix" "$rc" "${dir}/out"
pass "gira oracle fixture stale_base.json matches mock verifier verdict (blocked/review_policy_stale_base, exit 1)"

# 4. invalid -> review_policy_invalid (recorded mode but gate JSON missing)
fix="${FIXTURE_DIR}/invalid.json"
fix_repo="$(fixture_field "$fix" repo)"; fix_pr="$(fixture_field "$fix" pr_number)"
fix_head="$(fixture_field "$fix" review_evidence.head_sha)"; fix_base="$(fixture_field "$fix" review_evidence.base_sha)"
fix_tip="$(fixture_field "$fix" review_evidence.base_tip_sha)"; fix_policy="$(fixture_policy "$fix")"
dir="${TMP}/oracle_invalid"; rm -rf "$dir"
make_gh_fixture "$dir" "$fix_head" main "$fix_base" "$fix_policy" "$R_EMPTY" "404" "${dir}/merge.log" "pr-author" "$fix_tip" "$fix_policy" "[]" "" "ok" "$fix_pr"
set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo "$fix_repo" --pr "$fix_pr" >"${dir}/out" 2>&1; rc=$?; set -e
compare_fixture "$fix" "$rc" "${dir}/out"
pass "gira oracle fixture invalid.json matches mock verifier verdict (blocked/review_policy_invalid, exit 1)"

# 5. not_configured -> review_policy_not_configured (config missing at base)
fix="${FIXTURE_DIR}/not_configured.json"
fix_repo="$(fixture_field "$fix" repo)"; fix_pr="$(fixture_field "$fix" pr_number)"
fix_head="$(fixture_field "$fix" review_evidence.head_sha)"; fix_base="$(fixture_field "$fix" review_evidence.base_sha)"
fix_tip="$(fixture_field "$fix" review_evidence.base_tip_sha)"; fix_policy="$(fixture_policy "$fix")"
dir="${TMP}/oracle_notcfg"; rm -rf "$dir"
make_gh_fixture "$dir" "$fix_head" main "$fix_base" "$fix_policy" "$R_EMPTY" "ok" "${dir}/merge.log" "pr-author" "$fix_tip" "$fix_policy" "[]" "" "404" "$fix_pr"
set +e; env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo "$fix_repo" --pr "$fix_pr" >"${dir}/out" 2>&1; rc=$?; set -e
compare_fixture "$fix" "$rc" "${dir}/out"
pass "gira oracle fixture not_configured.json matches mock verifier verdict (blocked/review_policy_not_configured, exit 1)"

# --- F1 embedded LF/CR and full-string identifier validation regressions ---
F1_NL='
'
F1_CR="$(printf '\r')"

assert_no_f1_raw() {
  text="$1"; label="$2"
  case "$text" in
    *F1_RAW_MARK*) fail "${label}: echoed raw caller input" ;;
  esac
}

request_f1_case() {
  name="$1"; shift
  sentinel="${TMP}/f1_req_sent_${PASS}"
  hdir="${TMP}/f1_req_hdr_${PASS}"
  rm -rf "$hdir" "$sentinel"
  make_herdr "$hdir" 0 "should-not-run" "$sentinel"
  set +e
  env PATH="${hdir}:${VENV_PREFIX}/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-ok --scope scope-text --acceptance acceptance-text "$@" >"${TMP}/f1_req_out" 2>"${TMP}/f1_req_err"
  rc=$?
  set -e
  [ "$rc" -eq 2 ] || fail "${name}: exit=$rc want 2 out=$(cat "${TMP}/f1_req_out") err=$(cat "${TMP}/f1_req_err")"
  [ ! -e "$sentinel" ] || fail "${name}: herdr invoked"
  assert_no_verdict_words "$(cat "${TMP}/f1_req_out")$(cat "${TMP}/f1_req_err")" "$name"
  assert_no_f1_raw "$(cat "${TMP}/f1_req_out")$(cat "${TMP}/f1_req_err")" "$name"
  pass "$name"
}
for brname in LF CR; do
  if [ "$brname" = LF ]; then br="$F1_NL"; else br="$F1_CR"; fi
  request_f1_case "request --head embedded ${brname} rejected (exit 2)" --head "${HEAD_A}${br}F1_RAW_MARK 확인됨"
  request_f1_case "request --request-id embedded ${brname} rejected (exit 2)" --request-id "req-ok${br}F1_RAW_MARK 확인됨"
  request_f1_case "request --pr embedded ${brname} rejected (exit 2)" --pr "256${br}F1_RAW_MARK 확인됨"
  request_f1_case "request --repo embedded ${brname} rejected (exit 2)" --repo "StatPan/datapan-cli${br}F1_RAW_MARK 확인됨"
  request_f1_case "request --target embedded ${brname} rejected (exit 2)" --target "product-main${br}F1_RAW_MARK 확인됨"
done
request_f1_case "request --dry-run embedded newline rejected (exit 2)" --request-id "req-ok${F1_NL}F1_RAW_MARK 확인됨" --dry-run

SENT_F1_FREE="${TMP}/f1_req_free_sent"
make_herdr "${TMP}/f1_req_free" 0 "ok" "$SENT_F1_FREE"
set +e
env PATH="${TMP}/f1_req_free:${VENV_PREFIX}/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-free --scope "범위 설명${F1_NL}둘째 줄" --acceptance "수용 기준 유지" >"${TMP}/f1_req_free_out" 2>"${TMP}/f1_req_free_err"
rc=$?
set -e
[ "$rc" -eq 0 ] && [ -e "$SENT_F1_FREE" ] && [ "$(wc -l < "${TMP}/f1_req_free_out")" -eq 1 ] || fail "F1 freeform scope/acceptance preserved: rc=$rc out=$(cat "${TMP}/f1_req_free_out") err=$(cat "${TMP}/f1_req_free_err")"
assert_no_verdict_words "$(cat "${TMP}/f1_req_free_out")$(cat "${TMP}/f1_req_free_err")" "F1 freeform"
pass "request keeps free-form scope/acceptance behavior single-line and safe (exit 0)"

verify_f1_option_case() {
  name="$1"; repo_val="$2"; pr_val="$3"; head_val="$4"
  dir="${TMP}/f1_ver_${PASS}"
  rm -rf "$dir"; mkdir -p "$dir"
  cat > "${dir}/gh" <<EOF
#!/bin/sh
printf '%s\n' "\$*" >> "${dir}/gh.log"
exit 1
EOF
  chmod +x "${dir}/gh"
  set +e
  env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo "$repo_val" --pr "$pr_val" --head "$head_val" >"${dir}/out" 2>&1
  rc=$?
  set -e
  [ "$rc" -eq 2 ] || fail "${name}: exit=$rc want 2 out=$(cat "${dir}/out")"
  [ ! -e "${dir}/gh.log" ] || fail "${name}: gh invoked"
  assert_no_verdict_words "$(cat "${dir}/out")" "$name"
  assert_no_f1_raw "$(cat "${dir}/out")" "$name"
  pass "$name"
}
for brname in LF CR; do
  if [ "$brname" = LF ]; then br="$F1_NL"; else br="$F1_CR"; fi
  verify_f1_option_case "verify --repo embedded ${brname} rejected (exit 2)" "StatPan/datapan-cli${br}F1_RAW_MARK 확인됨" 256 "$HEAD_A"
  verify_f1_option_case "verify --pr embedded ${brname} rejected (exit 2)" StatPan/datapan-cli "256${br}F1_RAW_MARK 확인됨" "$HEAD_A"
  verify_f1_option_case "verify --head embedded ${brname} rejected (exit 2)" StatPan/datapan-cli 256 "${HEAD_A}${br}F1_RAW_MARK 확인됨"
done

verify_remote_meta_case() {
  name="$1"; head_val="$2"; base_sha_val="$3"; base_ref_val="$4"
  dir="${TMP}/f1_vmeta_${PASS}"
  rm -rf "$dir"; mkdir -p "$dir"
  python3 - "${dir}/pr.json" "$head_val" "$base_sha_val" "$base_ref_val" <<'PY'
import json, sys
out, head, base, ref = sys.argv[1:5]
json.dump({"head": {"sha": head}, "base": {"sha": base, "ref": ref}}, open(out, "w", encoding="utf-8"))
PY
  cat > "${dir}/gh" <<EOF
#!/bin/sh
printf '%s\n' "\$*" >> "${dir}/gh.log"
case "\${2-}" in
  repos/StatPan/datapan-cli/pulls/256)
    cat "${dir}/pr.json"
    exit 0
    ;;
esac
printf '%s\n' "\$*" >> "${dir}/unexpected.log"
exit 1
EOF
  chmod +x "${dir}/gh"
  set +e
  env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >"${dir}/out" 2>&1
  rc=$?
  set -e
  [ "$rc" -eq 1 ] && grep -q "live PR metadata invalid" "${dir}/out" && [ ! -e "${dir}/unexpected.log" ] || fail "${name}: rc=$rc out=$(cat "${dir}/out")"
  assert_no_f1_raw "$(cat "${dir}/out")" "$name"
  case "$(cat "${dir}/out")" in *확인됨*) fail "${name}: leaked verdict word" ;; esac
  pass "$name"
}
verify_remote_meta_case "verify rejects remote head_sha with trailing LF" "${HEAD_A}${F1_NL}" "$BASE_A" main
verify_remote_meta_case "verify rejects remote head_sha with embedded LF" "${HEAD_A}${F1_NL}F1_RAW_MARK 확인됨" "$BASE_A" main
verify_remote_meta_case "verify rejects remote base_sha with trailing CR" "$HEAD_A" "${BASE_A}${F1_CR}" main
verify_remote_meta_case "verify rejects remote base_ref with trailing LF" "$HEAD_A" "$BASE_A" "main${F1_NL}"
verify_remote_meta_case "verify rejects remote base_ref with embedded newline" "$HEAD_A" "$BASE_A" "main${F1_NL}F1_RAW_MARK 확인됨"

dir="${TMP}/f1_live_tip"
rm -rf "$dir"
make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK"
python3 - "${dir}/base_ref.json" "${BASE_A}${F1_NL}" <<'PY'
import json, sys
json.dump({"object": {"sha": sys.argv[2]}}, open(sys.argv[1], "w", encoding="utf-8"))
PY
set +e
env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >"${dir}/out" 2>&1
rc=$?
set -e
[ "$rc" -eq 1 ] && grep -q "reason=review_evidence_unavailable detail=live_base_tip_unavailable" "${dir}/out" || fail "verify remote live_base_tip trailing LF: rc=$rc out=$(cat "${dir}/out")"
assert_no_f1_raw "$(cat "${dir}/out")" "verify remote live_base_tip trailing LF"
pass "verify rejects remote live base tip SHA with trailing LF (exit 1)"

B_F1_HEAD_NL="$(receipt_body GO "${HEAD_A}${F1_NL}" main "$BASE_A" review-bot rev-1 https://example.test/rev-1 imp-1 https://example.test/imp-1 true "$EV_OK" '[]' '[]')"
dir="${TMP}/f1_receipt_sha"
rm -rf "$dir"
make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "[$(review_json 180 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_F1_HEAD_NL")]"
set +e
env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >"${dir}/out" 2>&1
rc=$?
set -e
[ "$rc" -eq 1 ] && grep -q "reason=recorded_review_invalid" "${dir}/out" || fail "receipt head_sha trailing LF: rc=$rc out=$(cat "${dir}/out")"
pass "verify rejects receipt head_sha with trailing LF (full-string SHA)"

EB_F1_HEAD_NL="$(evidence_body "${HEAD_A}${F1_NL}" main "$BASE_A" "$ACC_VALID" "$FALS_OK")"
run_evidence_raw_case "structured evidence head_sha trailing LF rejected (exit 3)" "$EB_F1_HEAD_NL" 3 "structured evidence head_sha mismatch"

merge_f1_option_case() {
  name="$1"; shift
  dir="${TMP}/f1_mrg_${PASS}"
  rm -rf "$dir"; mkdir -p "$dir"
  cat > "${dir}/gh" <<EOF
#!/bin/sh
printf '%s\n' "\$*" >> "${dir}/gh.log"
exit 99
EOF
  cat > "${dir}/gira" <<EOF
#!/bin/sh
printf '%s\n' "\$*" >> "${dir}/gira.log"
exit 99
EOF
  chmod +x "${dir}/gh" "${dir}/gira"
  set +e
  env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$MRG" --repo StatPan/datapan-cli --pr 256 --dry-run "$@" >"${dir}/out" 2>&1
  rc=$?
  set -e
  [ "$rc" -eq 2 ] && [ ! -e "${dir}/gh.log" ] && [ ! -e "${dir}/gira.log" ] || fail "${name}: rc=$rc out=$(cat "${dir}/out")"
  assert_no_verdict_words "$(cat "${dir}/out")" "$name"
  assert_no_f1_raw "$(cat "${dir}/out")" "$name"
  pass "$name"
}
for brname in LF CR; do
  if [ "$brname" = LF ]; then br="$F1_NL"; else br="$F1_CR"; fi
  merge_f1_option_case "merge --repo embedded ${brname} rejected (exit 2)" --repo "StatPan/datapan-cli${br}F1_RAW_MARK 확인됨"
  merge_f1_option_case "merge --pr embedded ${brname} rejected (exit 2)" --pr "256${br}F1_RAW_MARK 확인됨"
  merge_f1_option_case "merge --method embedded ${brname} rejected (exit 2)" --method "squash${br}F1_RAW_MARK 확인됨"
done

merge_f1_live_head_case() {
  name="$1"; payload="$2"
  dir="${TMP}/f1_mlive_${PASS}"
  rm -rf "$dir"; mkdir -p "$dir"
  cat > "${dir}/gh" <<EOF
#!/bin/sh
printf '%s\n' "\$*" >> "${dir}/gh.log"
if [ "\${1-}" = api ]; then
  printf '%s' "${payload}"
  exit 0
fi
exit 99
EOF
  cat > "${dir}/gira" <<EOF
#!/bin/sh
printf '%s\n' "\$*" >> "${dir}/gira.log"
exit 99
EOF
  chmod +x "${dir}/gh" "${dir}/gira"
  set +e
  env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$MRG" --repo StatPan/datapan-cli --pr 256 --dry-run >"${dir}/out" 2>&1
  rc=$?
  set -e
  [ "$rc" -eq 1 ] && grep -q "invalid live PR head SHA" "${dir}/out" && [ ! -e "${dir}/gira.log" ] && [ "$(wc -l < "${dir}/gh.log")" -eq 1 ] || fail "${name}: rc=$rc calls=$(wc -l < "${dir}/gh.log") out=$(cat "${dir}/out")"
  assert_no_f1_raw "$(cat "${dir}/out")" "$name"
  case "$(cat "${dir}/out")" in *확인됨*) fail "${name}: leaked verdict word" ;; esac
  pass "$name"
}
merge_f1_live_head_case "merge rejects remote live head SHA with embedded LF" "${HEAD_A}${F1_NL}F1_RAW_MARK 확인됨"
merge_f1_live_head_case "merge rejects remote live head SHA with trailing CR" "${HEAD_A}${F1_CR}"

# --- F2 central identifier / binding strictness tests ---
F2_LS="$(printf '\342\200\250')"

set_marked_json_field() {
  python3 - "$1" "$2" "$3" <<'PY'
import json, sys
body, path, value = sys.argv[1:4]
trimmed = body.strip()
markers = [
    "<!-- gira:independent-review/v1 -->",
    "<!-- gira:independent-review-evidence/v1 -->",
]
marker = next((m for m in markers if trimmed.startswith(m)), None)
if marker is None:
    raise SystemExit("missing marker")
obj = json.loads(trimmed[len(marker):].strip())
parts = path.split(".")
cur = obj
for part in parts[:-1]:
    cur = cur[int(part)] if isinstance(cur, list) else cur[part]
last = parts[-1]
if isinstance(cur, list):
    cur[int(last)] = value
else:
    cur[last] = value
print(marker + "\n" + json.dumps(obj))
PY
}

run_f2_receipt_case() {
  name="$1"; reviews="$2"; comments="$3"; want_rc="$4"; want_pattern="$5"; forbid="${6-}"
  dir="${TMP}/f2_${PASS}"
  rm -rf "$dir"
  make_gh_fixture "$dir" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$reviews" "ok" "${dir}/merge.log" "pr-author" "$BASE_A" "$POLICY_JSON" "$comments"
  set +e
  env PATH="${dir}:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >"${dir}/out" 2>&1
  rc=$?
  set -e
  [ "$rc" -eq "$want_rc" ] || fail "${name}: rc=$rc want=$want_rc out=$(cat "${dir}/out")"
  [ "$(wc -l < "${dir}/out")" -eq 1 ] || fail "${name}: output is not single-line: $(cat "${dir}/out")"
  grep -q "$want_pattern" "${dir}/out" || fail "${name}: missing ${want_pattern}: $(cat "${dir}/out")"
  if [ -n "$forbid" ]; then
    ! grep -q "$forbid" "${dir}/out" || fail "${name}: leaked raw ${forbid}: $(cat "${dir}/out")"
  fi
  pass "$name"
}

F2_REV_ID_NL="$(set_marked_json_field "$B_OK" reviewer.id "rev-1${F1_NL}F2_RAW 확인됨")"
run_f2_receipt_case "F2 rejects multiline receipt reviewer.id (exit 1)" "[$(review_json 501 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_REV_ID_NL")]" "" 1 "reason=recorded_review_invalid" "F2_RAW"
F2_IMP_ID_NL="$(set_marked_json_field "$B_OK" implementer.id "imp-1${F1_NL}F2_RAW")"
run_f2_receipt_case "F2 rejects multiline receipt implementer.id (exit 1)" "[$(review_json 502 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_IMP_ID_NL")]" "" 1 "reason=recorded_review_invalid" "F2_RAW"
F2_REV_REF_NL="$(set_marked_json_field "$B_OK" reviewer.run_ref "https://example.test/rev-1${F1_NL}F2_RAW")"
run_f2_receipt_case "F2 rejects multiline receipt reviewer.run_ref (exit 1)" "[$(review_json 503 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_REV_REF_NL")]" "" 1 "reason=recorded_review_invalid" "F2_RAW"
F2_IMP_REF_CR="$(set_marked_json_field "$B_OK" implementer.run_ref "https://example.test/imp-1${F1_CR}F2_RAW")"
run_f2_receipt_case "F2 rejects CR in receipt implementer.run_ref (exit 1)" "[$(review_json 504 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_IMP_REF_CR")]" "" 1 "reason=recorded_review_invalid" "F2_RAW"
F2_REV_ID_BOUND="$(set_marked_json_field "$B_OK" reviewer.id " rev-1")"
run_f2_receipt_case "F2 rejects boundary space in receipt reviewer.id (exit 1)" "[$(review_json 505 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_REV_ID_BOUND")]" "" 1 "reason=recorded_review_invalid" " rev-1"
F2_FINDING_ID_NL="$(set_marked_json_field "$B_BLK" findings.0.id "F1${F1_NL}F2_RAW 확인됨")"
run_f2_receipt_case "F2 rejects multiline finding id in blocked receipt (exit 1)" "[$(review_json 506 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_FINDING_ID_NL")]" "" 1 "reason=recorded_review_invalid" "F2_RAW"
F2_FINDING_ID_CR="$(set_marked_json_field "$B_BLK" findings.0.id "F1${F1_CR}")"
run_f2_receipt_case "F2 rejects trailing CR in finding id (exit 1)" "[$(review_json 507 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_FINDING_ID_CR")]" "" 1 "reason=recorded_review_invalid"
F2_RECORDER_NL="$(set_marked_json_field "$B_OK" recorder "review-bot${F1_NL}")"
run_f2_receipt_case "F2 rejects trailing LF in receipt recorder (exit 1)" "[$(review_json 508 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_RECORDER_NL")]" "" 1 "reason=recorded_review_invalid"
F2_REPO_NL="$(set_marked_json_field "$B_OK" repository "StatPan/datapan-cli${F1_NL}")"
run_f2_receipt_case "F2 rejects trailing LF in receipt repository (exit 1)" "[$(review_json 509 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_REPO_NL")]" "" 1 "reason=recorded_review_invalid"
F2_REV_ID_LS="$(set_marked_json_field "$B_OK" reviewer.id "rev-1${F2_LS}F2_RAW")"
run_f2_receipt_case "F2 rejects Unicode line separator in receipt reviewer.id (exit 1)" "[$(review_json 510 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_REV_ID_LS")]" "" 1 "reason=recorded_review_invalid" "F2_RAW"

F2_EB_REPO_NL="$(set_marked_json_field "$EB_OK" repository "StatPan/datapan-cli${F1_NL}")"
run_f2_receipt_case "F2 rejects trailing LF in evidence repository (exit 3)" "[$(review_json 511 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_OK")]" "[$(comment_json 9001 review-bot "$EV_URL" "$F2_EB_REPO_NL")]" 3 "structured evidence repository mismatch"
F2_EB_AUTHOR_NL="[$(comment_json 9001 "review-bot${F1_NL}F2_RAW" "$EV_URL" "$EB_OK")]"
run_f2_receipt_case "F2 rejects trailing LF in evidence comment author login (exit 3)" "[$(review_json 512 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_OK")]" "$F2_EB_AUTHOR_NL" 3 "author does not match trusted recorder" "F2_RAW"
F2_EB_URL_NL="$EV_URL${F1_NL}F2_RAW"
run_f2_receipt_case "F2 rejects trailing LF in evidence comment html_url (exit 3)" "[$(review_json 513 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_OK")]" "[$(comment_json 9001 review-bot "$F2_EB_URL_NL" "$EB_OK")]" 3 "target does not match pull request" "F2_RAW"
F2_REF_NL_BODY="$(set_marked_json_field "$B_OK" evidence_refs.0 "${EV_URL}${F1_NL}")"
run_f2_receipt_case "F2 rejects trailing LF in receipt evidence_refs URL (exit 1)" "[$(review_json 514 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_REF_NL_BODY")]" "" 1 "reason=recorded_review_invalid"
F2_API_LOGIN_NL="review-bot${F1_NL}F2_RAW 확인됨"
run_f2_receipt_case "F2 rejects multiline API review login and does not leak it (exit 1)" "[$(review_json 515 COMMENTED "$HEAD_A" "$F2_API_LOGIN_NL" 2026-12-23T10:00:00Z "$B_OK")]" "" 1 "reason=review_required_but_absent" "F2_RAW"
F2_API_STATE_NL="COMMENTED${F1_NL}F2_RAW"
run_f2_receipt_case "F2 rejects multiline API review state (exit 1)" "[$(review_json 516 "$F2_API_STATE_NL" "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$B_OK")]" "" 1 "reason=recorded_review_invalid" "F2_RAW"
F2_REV_ID_DISPLAY="$(set_marked_json_field "$B_OK" reviewer.id "rev-1 F2RAW 확인됨")"
run_f2_receipt_case "F2 encodes unsafe reviewer.id in success record (exit 0)" "[$(review_json 517 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_REV_ID_DISPLAY")]" "" 0 "reviewer=rev-1%20F2RAW%20" "rev-1 F2RAW"
F2_LIMIT_NL="$(set_marked_json_field "$B_OK" limitations.0 "free text${F1_NL}second line")"
run_f2_receipt_case "F2 preserves free-form receipt limitations newline (exit 0)" "[$(review_json 518 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_LIMIT_NL")]" "" 0 "확인됨"
F2_BLK_SUMMARY_NL="$(set_marked_json_field "$B_BLK" findings.0.summary "summary line 1${F1_NL}line 2")"
run_f2_receipt_case "F2 preserves free-form finding summary newline (exit 3)" "[$(review_json 519 COMMENTED "$HEAD_A" review-bot 2026-12-23T10:00:00Z "$F2_BLK_SUMMARY_NL")]" "" 3 "reason=recorded_review_blocked"
ACC_F2_FREEFORM='[{"criterion":"criterion line 1\nline 2","command":"cmd\narg","observed_output":"output\nline 2","status":"met","environment":"real"}]'
FALS_F2_FREEFORM='{"if_wrong_signal":"fail\ncase","observed":"observed\nline"}'
run_ev_case "F2 preserves free-form evidence fields with newlines (exit 0)" "$ACC_F2_FREEFORM" "$FALS_F2_FREEFORM" 0

# --- shared stale-base guard tests (34-39) ---
make_gh_fixture "${TMP}/g34" "$HEAD_A" main "$BASE_A" "$POLICY_JSON" "$R_OK" "ok" "${TMP}/g34/merge.log" "pr-author" "$BASE_B" "$POLICY_JSON"
set +e; env PATH="${TMP}/g34:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>"${TMP}/e34"; rc=$?; set -e
[ "$rc" -eq 1 ] && grep -q "reason=review_policy_stale_base" "${TMP}/e34" && grep -q "base_sha_stale" "${TMP}/e34" || fail "test 34 rc=$rc err=$(cat "${TMP}/e34")"
pass "verify Layer A fails closed with reason=review_policy_stale_base (detail=base_sha_stale) when live tip != pr.base.sha (exit 1)"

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
set +e; env PATH="${TMP}/g35:${VENV_PREFIX}/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null 2>"${TMP}/e35"; rc=$?; set -e
[ "$rc" -eq 1 ] && grep -q "reason=review_evidence_unavailable detail=live_base_tip_unavailable" "${TMP}/e35" || fail "test 35 rc=$rc err=$(cat "${TMP}/e35")"
pass "verify Layer A fails closed with review_evidence_unavailable detail=live_base_tip_unavailable on git/ref fetch error (exit 1)"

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
