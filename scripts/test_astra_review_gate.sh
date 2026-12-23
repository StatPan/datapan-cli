#!/bin/sh
set -eu

# Conformance tests for the split Astra review gate contract:
#   - request-astra-review.sh: exit 0/1/2 only, zero verdict words on stdout
#   - verify-astra-review.sh:  exit 0/1/2/3 only, head-bound ASTRA_VERDICT marker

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
      fail "${label}: stdout must not contain verdict words: ${text}"
      ;;
  esac
}

HEAD_A="1111111111111111111111111111111111111111"
HEAD_B="2222222222222222222222222222222222222222"

# 1. request --dry-run exits 0, zero verdict words, no send
out="$("$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-1 --scope "s" --acceptance "a" --dry-run)"
rc=$?
[ "$rc" -eq 0 ] || fail "test 1 exit=$rc want 0"
assert_no_verdict_words "$out" "test 1"
case "$out" in
  "DRY_RUN request_id=req-1 repo=StatPan/datapan-cli pr=256 head=${HEAD_A} target=product-main") ;;
  *) fail "test 1 unexpected stdout: $out" ;;
esac
pass "request --dry-run prints preview without verdict words (exit 0)"

# 2. request live with mock herdr exit 0 -> single REQUEST_SENT line, zero verdict words
FAKE_OK="${TMP}/bin-ok"
mkdir -p "$FAKE_OK"
printf '#!/bin/sh\necho "{\"type\":\"agent_prompted\"}"\nexit 0\n' > "${FAKE_OK}/herdr"
chmod +x "${FAKE_OK}/herdr"
out="$(env PATH="${FAKE_OK}:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-2 --scope "s" --acceptance "a")"
rc=$?
[ "$rc" -eq 0 ] || fail "test 2 exit=$rc want 0"
assert_no_verdict_words "$out" "test 2"
[ "$out" = "REQUEST_SENT request_id=req-2 repo=StatPan/datapan-cli pr=256 head=${HEAD_A}" ] || fail "test 2 unexpected stdout: $out"
pass "request live prints exact single REQUEST_SENT line without verdict words (exit 0)"

# 3. request missing herdr -> exit 1 (NOT 127)
set +e
out="$(env PATH="/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-3 --scope "s" --acceptance "a" 2>"${TMP}/t3.err")"
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "test 3 exit=$rc want 1"
[ -z "$out" ] || fail "test 3 expected empty stdout, got: $out"
pass "request missing herdr exits 1 (not 127)"

# 4. request herdr failing with exit 2 -> exit 1 (no collision, diagnostic on stderr)
FAKE_FAIL="${TMP}/bin-fail"
mkdir -p "$FAKE_FAIL"
printf '#!/bin/sh\necho "no session"\nexit 2\n' > "${FAKE_FAIL}/herdr"
chmod +x "${FAKE_FAIL}/herdr"
set +e
out="$(env PATH="${FAKE_FAIL}:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --pr 256 --head "$HEAD_A" --request-id req-4 --scope "s" --acceptance "a" 2>"${TMP}/t4.err")"
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "test 4 exit=$rc want 1"
[ -z "$out" ] || fail "test 4 expected empty stdout, got: $out"
grep -q "herdr_exit=2" "${TMP}/t4.err" || fail "test 4 missing internal exit diagnostic in stderr"
pass "request herdr failure exit 2 maps to exit 1 with diagnostic on stderr"

# 5. request rejects option-like values (--pr --dry-run, --acceptance --dry-run) -> exit 2, no send
for bad in "--pr --dry-run --scope s --acceptance a" "--pr 256 --scope s --acceptance --dry-run"; do
  set +e
  # shellcheck disable=SC2086
  out="$(env PATH="${FAKE_OK}:/usr/bin:/bin" "$REQ" --repo StatPan/datapan-cli --head "$HEAD_A" $bad 2>"${TMP}/t5.err")"
  rc=$?
  set -e
  [ "$rc" -eq 2 ] || fail "test 5 ($bad) exit=$rc want 2"
  [ -z "$out" ] || fail "test 5 ($bad) expected empty stdout, got: $out"
done
pass "request rejects option-like flag values without sending (exit 2)"

# 6. verify matching head + 확인됨 -> exit 0
printf 'ASTRA_VERDICT request_id=req-6 head=%s 판정=확인됨\n' "$HEAD_A" > "${TMP}/c6.txt"
out="$("$VER" --pr 256 --head "$HEAD_A" --comments-file "${TMP}/c6.txt")"
rc=$?
[ "$rc" -eq 0 ] || fail "test 6 exit=$rc want 0"
pass "verify matching head + 확인됨 exits 0"

# 7. verify matching head + 확인 안 됨 -> exit 3
printf 'ASTRA_VERDICT request_id=req-7 head=%s 판정=확인 안 됨\n' "$HEAD_A" > "${TMP}/c7.txt"
set +e
out="$("$VER" --pr 256 --head "$HEAD_A" --comments-file "${TMP}/c7.txt")"
rc=$?
set -e
[ "$rc" -eq 3 ] || fail "test 7 exit=$rc want 3"
pass "verify matching head + 확인 안 됨 exits 3"

# 8. verify stale head mismatch -> exit 1 (관측 불가)
printf 'ASTRA_VERDICT request_id=req-8 head=%s 판정=확인됨\n' "$HEAD_A" > "${TMP}/c8.txt"
set +e
out="$("$VER" --pr 256 --head "$HEAD_B" --comments-file "${TMP}/c8.txt")"
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "test 8 exit=$rc want 1"
pass "verify stale head mismatch exits 1 (관측 불가)"

# 9. verify no marker -> exit 1 (관측 불가)
printf 'ordinary comment without verdict marker\n' > "${TMP}/c9.txt"
set +e
out="$("$VER" --pr 256 --head "$HEAD_A" --comments-file "${TMP}/c9.txt")"
rc=$?
set -e
[ "$rc" -eq 1 ] || fail "test 9 exit=$rc want 1"
pass "verify missing marker exits 1 (관측 불가)"

# 10. verify latest verdict on same head wins (확인 안 됨 -> 확인됨 => 0; 확인됨 -> 확인 안 됨 => 3)
printf 'ASTRA_VERDICT request_id=req-10a head=%s 판정=확인 안 됨\nASTRA_VERDICT request_id=req-10b head=%s 판정=확인됨\n' "$HEAD_A" "$HEAD_A" > "${TMP}/c10a.txt"
"$VER" --pr 256 --head "$HEAD_A" --comments-file "${TMP}/c10a.txt" >/dev/null || fail "test 10a expected exit 0"
printf 'ASTRA_VERDICT request_id=req-10c head=%s 판정=확인됨\nASTRA_VERDICT request_id=req-10d head=%s 판정=확인 안 됨\n' "$HEAD_A" "$HEAD_A" > "${TMP}/c10b.txt"
set +e
"$VER" --pr 256 --head "$HEAD_A" --comments-file "${TMP}/c10b.txt" >/dev/null
rc=$?
set -e
[ "$rc" -eq 3 ] || fail "test 10b exit=$rc want 3"
pass "verify uses latest matching verdict on current head"

# 11. verify usage error / option-like flag value -> exit 2
set +e
"$VER" --pr --head "$HEAD_A" >/dev/null 2>&1
rc=$?
set -e
[ "$rc" -eq 2 ] || fail "test 11 exit=$rc want 2"
pass "verify rejects option-like flag values (exit 2)"

echo "ALL ${PASS} CONFORMANCE TESTS PASSED"
