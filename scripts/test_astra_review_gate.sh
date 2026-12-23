#!/bin/sh
set -eu

# Conformance tests for the hardened Astra review gate contract (16 cases):
#   - request-astra-review.sh: exit 0/1/2 only, ZERO verdict words in stdout+stderr,
#     strict input validation, never leaks raw herdr output
#   - verify-astra-review.sh:  exit 0/1/2/3 only, LIVE remote PR head lookup,
#     full-SHA exact full-line marker, author allowlist, expiry window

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
FRESH_TS="$(python3 - <<'PY'
import datetime as dt
print((dt.datetime.now(dt.timezone.utc) - dt.timedelta(minutes=5)).strftime("%Y-%m-%dT%H:%M:%SZ"))
PY
)"

# Helper: build mock herdr that records invocations to SENTINEL
make_herdr() {
  dir="$1"
  exit_code="$2"
  body_out="$3"
  sentinel="$4"
  mkdir -p "$dir"
  cat > "${dir}/herdr" <<EOF
#!/bin/sh
echo "invoked" >> "${sentinel}"
printf '%s\n' "${body_out}"
exit ${exit_code}
EOF
  chmod +x "${dir}/herdr"
}

# Helper: build mock gh serving a live PR head and comments JSON file
make_gh() {
  dir="$1"
  live_head="$2"
  comments_file="$3"
  mkdir -p "$dir"
  cat > "${dir}/gh" <<EOF
#!/bin/sh
if [ "\$1" = "api" ]; then
  case "\$2" in
    repos/*/pulls/*)
      printf '%s\n' "${live_head}"
      exit 0
      ;;
    repos/*/issues/*/comments)
      cat "${comments_file}"
      exit 0
      ;;
  esac
fi
exit 1
EOF
  chmod +x "${dir}/gh"
}

# 1. request --dry-run exits 0, zero verdict words (stdout+stderr), mock herdr NOT invoked
SENT1="${TMP}/sent1"
make_herdr "${TMP}/h1" 0 "ok" "$SENT1"
set +e
env PATH="${TMP}/h1:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-1 --scope "s" --acceptance "a" --dry-run >"${TMP}/o1" 2>"${TMP}/e1"
rc=$?
set -e
[ "$rc" -eq 0 ] || fail "test 1 exit=$rc want 0"
[ ! -e "$SENT1" ] || fail "test 1 mock herdr must not be invoked during --dry-run"
assert_no_verdict_words "$(cat "${TMP}/o1")$(cat "${TMP}/e1")" "test 1"
[ "$(cat "${TMP}/o1")" = "DRY_RUN request_id=req-1 repo=StatPan/datapan-cli pr=256 head=${HEAD_A} target=product-main" ] || fail "test 1 unexpected stdout"
pass "request --dry-run prints preview, zero verdict words, does not invoke herdr"

# 2. request live exits 0, single REQUEST_SENT line, zero verdict words (stdout+stderr), herdr invoked
SENT2="${TMP}/sent2"
make_herdr "${TMP}/h2" 0 '{"type":"agent_prompted"}' "$SENT2"
set +e
env PATH="${TMP}/h2:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-2 --scope "s" --acceptance "a" >"${TMP}/o2" 2>"${TMP}/e2"
rc=$?
set -e
[ "$rc" -eq 0 ] || fail "test 2 exit=$rc want 0"
[ -e "$SENT2" ] || fail "test 2 expected mock herdr invocation"
assert_no_verdict_words "$(cat "${TMP}/o2")$(cat "${TMP}/e2")" "test 2"
[ "$(cat "${TMP}/o2")" = "REQUEST_SENT request_id=req-2 repo=StatPan/datapan-cli pr=256 head=${HEAD_A}" ] || fail "test 2 unexpected stdout"
pass "request live prints exact REQUEST_SENT single line without verdict words"

# 3. request missing herdr -> exit 1 (not 127), empty stdout, zero verdict words
set +e
env PATH="/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-3 --scope "s" --acceptance "a" >"${TMP}/o3" 2>"${TMP}/e3"
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "test 3 exit=$rc want 1"
[ ! -s "${TMP}/o3" ] || fail "test 3 expected empty stdout"
assert_no_verdict_words "$(cat "${TMP}/o3")$(cat "${TMP}/e3")" "test 3"
pass "request missing herdr exits 1 with zero verdict words"

# 4. request failing herdr that prints verdict words -> exit 1, zero verdict words in stdout+stderr
SENT4="${TMP}/sent4"
make_herdr "${TMP}/h4" 2 "fake reviewer leak: 확인됨 확인 안 됨 관측 불가" "$SENT4"
set +e
env PATH="${TMP}/h4:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-4 --scope "s" --acceptance "a" >"${TMP}/o4" 2>"${TMP}/e4"
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "test 4 exit=$rc want 1"
[ ! -s "${TMP}/o4" ] || fail "test 4 expected empty stdout"
assert_no_verdict_words "$(cat "${TMP}/o4")$(cat "${TMP}/e4")" "test 4"
grep -q "herdr_exit=2" "${TMP}/e4" || fail "test 4 missing herdr_exit=2 diagnostic"
pass "request masks raw herdr failure output so verdict words never leak to stderr"

# 5. request rejects option-like flag values -> exit 2, never sends, zero verdict words
SENT5="${TMP}/sent5"
make_herdr "${TMP}/h5" 0 "ok" "$SENT5"
for bad in "--pr --dry-run --scope s --acceptance a" "--pr 256 --scope s --acceptance --dry-run"; do
  set +e
  # shellcheck disable=SC2086
  env PATH="${TMP}/h5:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --head "$HEAD_A" $bad >"${TMP}/o5" 2>"${TMP}/e5"
  rc=$?
  set -e
  [ "$rc" -eq 2 ] || fail "test 5 ($bad) exit=$rc want 2"
  [ ! -e "$SENT5" ] || fail "test 5 ($bad) must not invoke herdr"
  assert_no_verdict_words "$(cat "${TMP}/o5")$(cat "${TMP}/e5")" "test 5 ($bad)"
done
pass "request rejects option-like flag values without invoking herdr (exit 2)"

# 6. request rejects malformed caller inputs (request_id, short head, non-numeric pr) -> exit 2, never sends
SENT6="${TMP}/sent6"
make_herdr "${TMP}/h6" 0 "ok" "$SENT6"
for args in \
  "--pr 256 --head ${HEAD_A} --request-id bad_id! --scope s --acceptance a" \
  "--pr 256 --head 394ee5b --request-id req-ok --scope s --acceptance a" \
  "--pr abc --head ${HEAD_A} --request-id req-ok --scope s --acceptance a"; do
  set +e
  # shellcheck disable=SC2086
  env PATH="${TMP}/h6:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli $args >"${TMP}/o6" 2>"${TMP}/e6"
  rc=$?
  set -e
  [ "$rc" -eq 2 ] || fail "test 6 ($args) exit=$rc want 2"
  [ ! -e "$SENT6" ] || fail "test 6 ($args) must not invoke herdr"
  assert_no_verdict_words "$(cat "${TMP}/o6")$(cat "${TMP}/e6")" "test 6 ($args)"
done
pass "request rejects malformed request_id, short head SHA, and non-numeric pr (exit 2)"

# 7. verify live head + trusted author + fresh timestamp + 확인됨 -> exit 0
printf '[{"user":{"login":"StatPan"},"created_at":"%s","body":"ASTRA_VERDICT request_id=req-7 head=%s 판정=확인됨"}]\n' "$FRESH_TS" "$HEAD_A" > "${TMP}/c7.json"
make_gh "${TMP}/g7" "$HEAD_A" "${TMP}/c7.json"
env PATH="${TMP}/g7:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" >/dev/null || fail "test 7 expected exit 0"
pass "verify accepts fresh trusted exact marker for live PR head (exit 0)"

# 8. verify live head + trusted author + fresh timestamp + 확인 안 됨 -> exit 3
printf '[{"user":{"login":"StatPan"},"created_at":"%s","body":"ASTRA_VERDICT request_id=req-8 head=%s 판정=확인 안 됨"}]\n' "$FRESH_TS" "$HEAD_A" > "${TMP}/c8.json"
make_gh "${TMP}/g8" "$HEAD_A" "${TMP}/c8.json"
set +e
env PATH="${TMP}/g8:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null
rc=$?
set -e
[ "$rc" -eq 3 ] || fail "test 8 exit=$rc want 3"
pass "verify returns exit 3 for explicit 확인 안 됨 on live PR head"

# 9. verify rejects stale caller-supplied --head when remote PR moved to HEAD_B -> exit 1
make_gh "${TMP}/g9" "$HEAD_B" "${TMP}/c7.json"
set +e
env PATH="${TMP}/g9:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" >/dev/null
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "test 9 exit=$rc want 1"
pass "verify ignores caller --head bypass when remote PR head moved (exit 1)"

# 10. verify rejects comment bound to old head when remote PR is on HEAD_B -> exit 1
set +e
env PATH="${TMP}/g9:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "test 10 exit=$rc want 1"
pass "verify rejects verdict bound to stale commit (exit 1)"

# 11. verify rejects expired verdict -> exit 1
printf '[{"user":{"login":"StatPan"},"created_at":"2020-01-01T00:00:00Z","body":"ASTRA_VERDICT request_id=req-11 head=%s 판정=확인됨"}]\n' "$HEAD_A" > "${TMP}/c11.json"
make_gh "${TMP}/g11" "$HEAD_A" "${TMP}/c11.json"
set +e
env PATH="${TMP}/g11:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "test 11 exit=$rc want 1"
pass "verify rejects expired verdict (exit 1)"

# 12. verify rejects untrusted author -> exit 1
printf '[{"user":{"login":"outsider"},"created_at":"%s","body":"ASTRA_VERDICT request_id=req-12 head=%s 판정=확인됨"}]\n' "$FRESH_TS" "$HEAD_A" > "${TMP}/c12.json"
make_gh "${TMP}/g12" "$HEAD_A" "${TMP}/c12.json"
set +e
env PATH="${TMP}/g12:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "test 12 exit=$rc want 1"
pass "verify rejects verdict from untrusted author (exit 1)"

# 13. verify rejects malformed markers (missing request_id, 7-char prefix, quoted, suffix tampered)
cat > "${TMP}/c13.json" <<EOF
[
  {"user":{"login":"StatPan"},"created_at":"${FRESH_TS}","body":"ASTRA_VERDICT head=${HEAD_A} 판정=확인됨"},
  {"user":{"login":"StatPan"},"created_at":"${FRESH_TS}","body":"ASTRA_VERDICT request_id=req-13b head=1111111 판정=확인됨"},
  {"user":{"login":"StatPan"},"created_at":"${FRESH_TS}","body":"> ASTRA_VERDICT request_id=req-13c head=${HEAD_A} 판정=확인됨"},
  {"user":{"login":"StatPan"},"created_at":"${FRESH_TS}","body":"\"ASTRA_VERDICT request_id=req-13d head=${HEAD_A} 판정=확인됨\""},
  {"user":{"login":"StatPan"},"created_at":"${FRESH_TS}","body":"ASTRA_VERDICT request_id=req-13e head=${HEAD_A} 판정=확인됨 아님"}
]
EOF
make_gh "${TMP}/g13" "$HEAD_A" "${TMP}/c13.json"
set +e
env PATH="${TMP}/g13:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "test 13 exit=$rc want 1"
pass "verify rejects missing request_id, short SHA, quoted, and suffix-tampered markers"

# 14. verify --request-id mismatch -> exit 1
set +e
env PATH="${TMP}/g7:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 --request-id req-other >/dev/null
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "test 14 exit=$rc want 1"
pass "verify rejects --request-id mismatch (exit 1)"

# 15. verify uses latest valid verdict on live head (both directions)
cat > "${TMP}/c15a.json" <<EOF
[
  {"user":{"login":"StatPan"},"created_at":"${FRESH_TS}","body":"ASTRA_VERDICT request_id=req-15a head=${HEAD_A} 판정=확인 안 됨"},
  {"user":{"login":"StatPan"},"created_at":"${FRESH_TS}","body":"ASTRA_VERDICT request_id=req-15b head=${HEAD_A} 판정=확인됨"}
]
EOF
make_gh "${TMP}/g15a" "$HEAD_A" "${TMP}/c15a.json"
env PATH="${TMP}/g15a:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null || fail "test 15a expected exit 0"

cat > "${TMP}/c15b.json" <<EOF
[
  {"user":{"login":"StatPan"},"created_at":"${FRESH_TS}","body":"ASTRA_VERDICT request_id=req-15c head=${HEAD_A} 판정=확인됨"},
  {"user":{"login":"StatPan"},"created_at":"${FRESH_TS}","body":"ASTRA_VERDICT request_id=req-15d head=${HEAD_A} 판정=확인 안 됨"}
]
EOF
make_gh "${TMP}/g15b" "$HEAD_A" "${TMP}/c15b.json"
set +e
env PATH="${TMP}/g15b:/usr/bin:/bin" "$VER" --repo StatPan/datapan-cli --pr 256 >/dev/null
rc=$?
set -e
[ "$rc" -eq 3 ] || fail "test 15b exit=$rc want 3"
pass "verify selects latest valid verdict on live head (both directions)"

# 16. verify usage / option-like flag / malformed pr / malformed head -> exit 2
for args in "--pr --head ${HEAD_A}" "--pr abc --repo StatPan/datapan-cli" "--pr 256 --repo StatPan/datapan-cli --head 1111111"; do
  set +e
  # shellcheck disable=SC2086
  "$VER" $args >/dev/null 2>&1
  rc=$?
  set -e
  [ "$rc" -eq 2 ] || fail "test 16 ($args) exit=$rc want 2"
done
pass "verify rejects option-like flags, non-numeric pr, and short head (exit 2)"

echo "ALL ${PASS} CONFORMANCE TESTS PASSED"
