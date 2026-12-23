#!/bin/sh
set -eu

# Verify a gira:independent-review/v1 PR review receipt bound to the LIVE
# remote PR head, base SHA, base ref, and base-committed review policy.
# Mirrors apps/gira/internal/gira/finish_review_policy.go rules.
#
# Exit codes:
#   0  확인됨 (valid current-head/base GO receipt with clear history)
#   1  관측 불가 (missing/stale/malformed receipt, policy missing/ineligible,
#      head mismatch, or GitHub API failure)
#   2  usage or validation error
#   3  확인 안 됨 (current BLOCKED receipt, unresolved blocking finding, or
#      active CHANGES_REQUESTED review)

usage() {
  cat >&2 <<'EOF'
Usage:
  scripts/verify-astra-review.sh --pr PR_NUMBER [--repo OWNER/REPO] [--head SHA40]

Defaults:
  --repo  auto-detected from git remote origin (OWNER/REPO)

Notes:
  - Reads .gira/config.yaml and config/independent-review-gate.v1.json from
    the immutable PR base commit, never from local checkout or PR head.
    The CLI gate supports finish_review_policy=required_or_recorded_independent only.
  - Always queries live remote PR head SHA, base SHA, and base ref.
  - Rejects duplicate/non-ASCII JSON keys and non-RFC3339Nano submitted_at values.
  - Evaluates GitHub PR reviews (state=COMMENTED) beginning with:
      <!-- gira:independent-review/v1 -->
  - GO receipts require structured behavioral evidence in a PR comment
    referenced by evidence_refs:
      https://github.com/OWNER/REPO/pull/PR#issuecomment-ID
    authored by the trusted recorder with marker:
      <!-- gira:independent-review-evidence/v1 -->
    and bound to the same repository, PR, head SHA, base SHA, and base ref.

Exit codes:
  0  verified GO receipt for live PR head/base
  1  unavailable (missing, stale, malformed, policy error, or API failure)
  2  usage or validation error
  3  blocked (BLOCKED receipt, unresolved blocking finding, or CHANGES_REQUESTED)
EOF
}

normalize_repo() {
  raw="$1"
  raw="${raw%.git}"
  case "$raw" in
    git@github.com:*) printf '%s\n' "${raw#git@github.com:}" ;;
    ssh://git@github.com/*) printf '%s\n' "${raw#ssh://git@github.com/}" ;;
    https://github.com/*) printf '%s\n' "${raw#https://github.com/}" ;;
    http://github.com/*) printf '%s\n' "${raw#http://github.com/}" ;;
    */*) printf '%s\n' "$raw" ;;
    *) printf '' ;;
  esac
}

require_flag_value() {
  flag="$1"
  count="$2"
  val="${3-}"
  if [ "$count" -lt 2 ] || [ -z "$val" ]; then
    echo "missing value for ${flag}" >&2
    usage
    exit 2
  fi
  case "$val" in
    -*)
      echo "missing value for ${flag}: option token rejected" >&2
      usage
      exit 2
      ;;
  esac
}

has_line_break() {
  nl='
'
  cr="$(printf '\r')"
  case "$1" in
    *"$nl"*|*"$cr"*) return 0 ;;
  esac
  return 1
}

matches_ere() {
  if has_line_break "$1"; then
    return 1
  fi
  printf '%s\n' "$1" | grep -Eq "$2"
}

PR=""
REPO=""
EXPECTED_HEAD=""

while [ $# -gt 0 ]; do
  case "$1" in
    -h|--help)
      usage
      exit 2
      ;;
    --pr)
      require_flag_value "$1" "$#" "${2-}"
      PR="$2"
      shift 2
      ;;
    --repo)
      require_flag_value "$1" "$#" "${2-}"
      REPO="$2"
      shift 2
      ;;
    --head)
      require_flag_value "$1" "$#" "${2-}"
      EXPECTED_HEAD="$2"
      shift 2
      ;;
    -*)
      echo "unknown option" >&2
      usage
      exit 2
      ;;
    *)
      echo "unexpected positional argument" >&2
      usage
      exit 2
      ;;
  esac
done

if has_line_break "$PR" || has_line_break "$REPO" || has_line_break "$EXPECTED_HEAD"; then
  echo "invalid option value: embedded line break" >&2
  exit 2
fi

if [ -z "$REPO" ]; then
  origin_url="$(git remote get-url origin 2>/dev/null || true)"
  REPO="$(normalize_repo "$origin_url")"
fi

if [ -z "$PR" ] || [ -z "$REPO" ]; then
  echo "missing required field: pr/repo" >&2
  usage
  exit 2
fi
if ! matches_ere "$PR" '^[0-9]+$'; then
  echo "invalid --pr: must be numeric PR number" >&2
  exit 2
fi
if ! matches_ere "$REPO" '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$'; then
  echo "invalid --repo: must match OWNER/REPO" >&2
  exit 2
fi
if [ -n "$EXPECTED_HEAD" ]; then
  EXPECTED_HEAD="$(printf '%s' "$EXPECTED_HEAD" | tr 'A-F' 'a-f')"
  if ! matches_ere "$EXPECTED_HEAD" '^[0-9a-f]{40}$'; then
    echo "invalid --head: must be full 40-char hex SHA" >&2
    exit 2
  fi
fi

if ! command -v gh >/dev/null 2>&1; then
  echo "관측 불가: gh command not found" >&2
  exit 1
fi
if ! command -v python3 >/dev/null 2>&1; then
  echo "관측 불가: python3 command not found" >&2
  exit 1
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

set +e
gh api "repos/${REPO}/pulls/${PR}" > "${TMP_DIR}/pr.json" 2>/dev/null
pr_rc=$?
set -e
if [ "$pr_rc" -ne 0 ]; then
  echo "관측 불가: reason=review_evidence_unavailable failed to query live PR metadata (gh_exit=${pr_rc})" >&2
  exit 1
fi

set +e
meta_out="$(python3 - "${TMP_DIR}/pr.json" "$EXPECTED_HEAD" <<'PY'
import json, re, sys, unicodedata
pr_path, exp_head = sys.argv[1:3]
data = json.load(open(pr_path, encoding="utf-8"))
head_raw = (data.get("head") or {}).get("sha")
base = data.get("base") or {}
base_sha_raw = base.get("sha")
base_ref = base.get("ref")
sha_re = re.compile(r"^[0-9a-fA-F]{40}$")
def valid_ref(value):
    if not isinstance(value, str) or not value or value != value.strip():
        return False
    for ch in value:
        if ch.isspace() or unicodedata.category(ch) in ("Cc", "Cf", "Zl", "Zp"):
            return False
    return True
if (
    not isinstance(head_raw, str)
    or not isinstance(base_sha_raw, str)
    or not sha_re.fullmatch(head_raw)
    or not sha_re.fullmatch(base_sha_raw)
    or not valid_ref(base_ref)
):
    print("INVALID_PR_META", file=sys.stderr)
    sys.exit(10)
head = head_raw.lower()
base_sha = base_sha_raw.lower()
if exp_head and exp_head != head:
    print("HEAD_MISMATCH", file=sys.stderr)
    sys.exit(11)
print(base_sha)
print(base_ref)
PY
)"
meta_rc=$?
set -e
if [ "$meta_rc" -ne 0 ]; then
  echo "관측 불가: reason=review_evidence_unavailable live PR metadata invalid or --head does not match live head" >&2
  exit 1
fi
base_sha="$(printf '%s\n' "$meta_out" | sed -n '1p')"
base_ref="$(printf '%s\n' "$meta_out" | sed -n '2p')"

# Layer A: verify live target branch tip equals pr.base.sha BEFORE reading policy.
set +e
gh api "repos/${REPO}/git/ref/heads/${base_ref}" > "${TMP_DIR}/base_ref.json" 2>/dev/null
ref_rc=$?
set -e
if [ "$ref_rc" -ne 0 ]; then
  echo "관측 불가: reason=review_evidence_unavailable detail=live_base_tip_unavailable (${base_ref})" >&2
  exit 1
fi

set +e
live_base_tip="$(python3 - "${TMP_DIR}/base_ref.json" <<'PY'
import json, re, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
raw = (data.get("object") or {}).get("sha")
if not isinstance(raw, str) or not re.fullmatch(r"^[0-9a-fA-F]{40}$", raw):
    sys.exit(1)
print(raw.lower())
PY
)"
tip_meta_rc=$?
set -e
if [ "$tip_meta_rc" -ne 0 ]; then
  echo "관측 불가: reason=review_evidence_unavailable detail=live_base_tip_unavailable (${base_ref})" >&2
  exit 1
fi

if [ "$live_base_tip" != "$base_sha" ]; then
  echo "관측 불가: reason=review_policy_stale_base detail=base_sha_stale pr_base=${base_sha} base_tip_sha=${live_base_tip} live_tip=${live_base_tip} base_ref=${base_ref}" >&2
  exit 1
fi

# Read committed base .gira/config.yaml strictly from the immutable base commit.
# We only inspect the exact top-level finish_review_policy scalar; this avoids
# duplicating Gira's full YAML/TOML parser and rejects nested/duplicate policy keys.
set +e
gh api "repos/${REPO}/contents/.gira/config.yaml" --method GET -f "ref=${base_sha}" > "${TMP_DIR}/gira_cfg.json" 2>"${TMP_DIR}/gira_cfg.err"
gira_yaml_rc=$?
set -e
CONFIG_PATH=".gira/config.yaml"
if [ "$gira_yaml_rc" -ne 0 ]; then
  if grep -Eqi '404|not found' "${TMP_DIR}/gira_cfg.err"; then
    echo "관측 불가: reason=review_policy_not_configured no committed ${CONFIG_PATH} at base ${base_sha}" >&2
  else
    echo "관측 불가: reason=review_evidence_unavailable failed to read base ${CONFIG_PATH} at ${base_sha} (gh_exit=${gira_yaml_rc})" >&2
  fi
  exit 1
fi

set +e
base_policy="$(python3 - "${TMP_DIR}/gira_cfg.json" "$CONFIG_PATH" <<'PY'
import base64, json, re, sys
meta_path, path = sys.argv[1:3]
try:
    meta = json.load(open(meta_path, encoding="utf-8"))
    if meta.get("type") != "file" or meta.get("path") != path or meta.get("encoding") != "base64":
        raise ValueError("metadata")
    text = base64.b64decode("".join((meta.get("content") or "").split())).decode("utf-8")
except Exception:
    print("INVALID")
    sys.exit(0)
policy_values = []
saw_nested_policy = False
for raw_line in text.splitlines():
    stripped = raw_line.strip()
    if not stripped or stripped.startswith("#"):
        continue
    if re.match(r"^finish_review_policy\s*:", stripped):
        if raw_line[:1] in (" ", "\t"):
            saw_nested_policy = True
            continue
        value = stripped.split(":", 1)[1].strip()
        if len(value) >= 2 and value[0] == value[-1] and value[0] in ("'", '"'):
            value = value[1:-1].strip()
        elif " #" in value:
            value = value.split(" #", 1)[0].strip()
        policy_values.append(value)
if saw_nested_policy or len(policy_values) > 1:
    print("INVALID")
elif not policy_values:
    print("NOT_CONFIGURED")
else:
    value = policy_values[0]
    if value == "required_or_recorded_independent":
        print("required_or_recorded_independent")
    elif value in ("required", "none"):
        print(f"UNSUPPORTED:{value}")
    else:
        print("INVALID")
PY
)"
base_policy_rc=$?
set -e
if [ "$base_policy_rc" -ne 0 ]; then
  echo "관측 불가: reason=review_policy_invalid failed to parse base ${CONFIG_PATH} at ${base_sha}" >&2
  exit 1
fi
case "$base_policy" in
  required_or_recorded_independent) ;;
  UNSUPPORTED:required|UNSUPPORTED:none)
    echo "관측 불가: reason=review_policy_invalid detail=unsupported_finish_review_policy finish_review_policy=${base_policy#UNSUPPORTED:} (datapan-cli independent-review gate supports required_or_recorded_independent only)" >&2
    exit 1
    ;;
  NOT_CONFIGURED)
    echo "관측 불가: reason=review_policy_not_configured no top-level finish_review_policy in base ${CONFIG_PATH} at ${base_sha}" >&2
    exit 1
    ;;
  *)
    echo "관측 불가: reason=review_policy_invalid invalid, duplicate, or nested finish_review_policy in base ${CONFIG_PATH} at ${base_sha}" >&2
    exit 1
    ;;
esac

POLICY_FILE="config/independent-review-gate.v1.json"
set +e
gh api "repos/${REPO}/contents/${POLICY_FILE}" --method GET -f "ref=${base_sha}" > "${TMP_DIR}/cfg.json" 2>"${TMP_DIR}/cfg.err"
cfg_rc=$?
set -e
if [ "$cfg_rc" -ne 0 ]; then
  if grep -Eqi '404|not found' "${TMP_DIR}/cfg.err"; then
    echo "관측 불가: reason=review_policy_invalid recorded review gate ${POLICY_FILE} missing at base ${base_sha}" >&2
  else
    echo "관측 불가: reason=review_evidence_unavailable failed to read base policy ${POLICY_FILE} at ref=${base_sha} (gh_exit=${cfg_rc})" >&2
  fi
  exit 1
fi

set +e
gh api "repos/${REPO}/pulls/${PR}/reviews" --paginate --slurp > "${TMP_DIR}/reviews.json" 2>/dev/null
rev_rc=$?
set -e
if [ "$rev_rc" -ne 0 ]; then
  echo "관측 불가: reason=review_evidence_unavailable failed to read PR reviews (gh_exit=${rev_rc})" >&2
  exit 1
fi

set +e
gh api "repos/${REPO}/issues/${PR}/comments" --paginate --slurp > "${TMP_DIR}/comments.json" 2>/dev/null
cmt_rc=$?
set -e
if [ "$cmt_rc" -ne 0 ]; then
  echo "관측 불가: reason=review_evidence_unavailable failed to read PR comments (gh_exit=${cmt_rc})" >&2
  exit 1
fi

python3 - "$REPO" "$PR" "${TMP_DIR}/pr.json" "${TMP_DIR}/cfg.json" "$POLICY_FILE" "${TMP_DIR}/reviews.json" "${TMP_DIR}/comments.json" "$base_policy" <<'PY'
import base64
import datetime as dt
import json
import re
import sys
import unicodedata
import urllib.parse

MARKER = "<!-- gira:independent-review/v1 -->"
SCHEMA = "gira-independent-review/v1"
EVIDENCE_MARKER = "<!-- gira:independent-review-evidence/v1 -->"
EVIDENCE_SCHEMA = "gira-independent-review-evidence/v1"
SHA_RE = re.compile(r"^[0-9a-fA-F]{40}$")
BASE_REF_RE = re.compile(r"^[^\s\x00-\x1f\x7f]+$")
# Keep receipt keys exactly aligned with gira's IndependentReviewReceipt so a
# receipt accepted here is also accepted by `gira ticket finish`.
ALLOWED_KEYS = {
    "schema_version",
    "repository",
    "pull_request",
    "head_sha",
    "base_ref",
    "base_sha",
    "verdict",
    "reviewer",
    "implementer",
    "recorder",
    "independent",
    "evidence_refs",
    "findings",
    "supersedes_review_ids",
    "limitations",
}
IDENTITY_KEYS = {"id", "kind", "run_ref"}
FINDING_KEYS = {"id", "severity", "status", "summary", "evidence_refs"}
ACCEPTANCE_KEYS = {"criterion", "command", "observed_output", "status", "environment", "scope_note"}
FALSIFICATION_KEYS = {"if_wrong_signal", "observed"}
EVIDENCE_ALLOWED_KEYS = {
    "schema_version",
    "repository",
    "pull_request",
    "head_sha",
    "base_sha",
    "base_ref",
    "acceptance_evidence",
    "falsification",
    "code_notes",
}
EVIDENCE_REQUIRED_KEYS = EVIDENCE_ALLOWED_KEYS - {"code_notes"}


def fail(code: int, msg: str) -> None:
    print(one_line(msg))
    sys.exit(code)


def _reject_duplicate_keys(pairs):
    obj = {}
    seen = set()
    for key, value in pairs:
        if any(ord(ch) > 127 for ch in key):
            raise ValueError("non-ASCII JSON key rejected")
        folded = key.lower()
        if folded in seen:
            raise ValueError("duplicate JSON key rejected")
        seen.add(folded)
        obj[key] = value
    return obj


def strict_decoder():
    return json.JSONDecoder(object_pairs_hook=_reject_duplicate_keys)


RFC3339_NANO_RE = re.compile(
    r"^([0-9]{4})-([0-9]{2})-([0-9]{2})T([0-9]{2}):([0-9]{2}):([0-9]{2})"
    r"(?:\.([0-9]{1,9}))?(Z|[+-][0-9]{2}:[0-9]{2})$"
)


def parse_rfc3339(raw: str) -> dt.datetime:
    val = raw.strip()
    match = RFC3339_NANO_RE.fullmatch(val)
    if not match:
        raise ValueError("invalid RFC3339Nano timestamp")
    year, month, day, hour, minute, second, frac, zone = match.groups()
    micro = int((frac or "").ljust(6, "0")[:6])
    if zone == "Z":
        tz = dt.timezone.utc
    else:
        off_hour = int(zone[1:3])
        off_minute = int(zone[4:6])
        if off_hour > 23 or off_minute > 59:
            raise ValueError("invalid RFC3339Nano offset")
        delta = dt.timedelta(hours=off_hour, minutes=off_minute)
        if zone[0] == "-":
            delta = -delta
        tz = dt.timezone(delta)
    return dt.datetime(
        int(year), int(month), int(day), int(hour), int(minute), int(second), micro, tzinfo=tz
    )


def is_full_sha(val) -> bool:
    return isinstance(val, str) and bool(SHA_RE.fullmatch(val))


LABEL_RE = re.compile(r"^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")


def valid_evidence_refs(refs) -> bool:
    if not isinstance(refs, list) or len(refs) == 0:
        return False
    for ref in refs:
        s = strict_url_identifier(ref)
        if s is None:
            return False
        parsed = urllib.parse.urlparse(s)
        if parsed.scheme != "https" or not parsed.netloc:
            return False
        if parsed.username is not None or parsed.password is not None:
            return False
        try:
            _ = parsed.port
        except ValueError:
            return False
        host = parsed.hostname or ""
        if not host or host.startswith(".") or host.endswith(".") or ".." in host:
            return False
        labels = host.split(".")
        if not all(LABEL_RE.fullmatch(lbl) for lbl in labels):
            return False
    return True


def is_non_empty_str(val) -> bool:
    return isinstance(val, str) and val.strip() != ""


def strict_identifier(val):
    """Return raw identifier iff single-line, no controls/line separators,
    and no leading/trailing whitespace. Never strip whitespace as acceptance."""
    if not isinstance(val, str) or val == "":
        return None
    if val != val.strip():
        return None
    for ch in val:
        if ch in "\r\n" or unicodedata.category(ch) in ("Cc", "Cf", "Zl", "Zp"):
            return None
    return val


def valid_ref_identifier(val) -> bool:
    ref = strict_identifier(val)
    if ref is None or not BASE_REF_RE.fullmatch(ref):
        return False
    return True


def strict_url_identifier(val):
    raw = strict_identifier(val)
    if raw is None or any(ch.isspace() for ch in raw):
        return None
    return raw


def one_line(text) -> str:
    return "".join(
        " " if ch in "\r\n" or unicodedata.category(ch) in ("Cc", "Cf", "Zl", "Zp") else ch
        for ch in str(text)
    )


DISPLAY_SAFE = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._:/@-"


def display_identifier(value) -> str:
    return urllib.parse.quote(str(value), safe=DISPLAY_SAFE)


def non_empty_strings(vals) -> bool:
    return isinstance(vals, list) and len(vals) > 0 and all(is_non_empty_str(v) for v in vals)


GATE_SCHEMA = "independent-review-gate/v1"
GATE_POLICY = "required_or_recorded_independent"
GATE_KEYS = {"schema_version", "policy", "allowed_recorders", "allowed_base_branches"}


def valid_github_login(login: str) -> bool:
    return isinstance(login, str) and bool(
        re.fullmatch(r"[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?", login)
    )


def strict_login(val):
    login = strict_identifier(val)
    if login is None or not valid_github_login(login):
        return None
    return login


def parse_gate_policy(text: str) -> dict:
    try:
        obj = json.loads(text, object_pairs_hook=_reject_duplicate_keys)
    except Exception as exc:
        fail(1, f"관측 불가: reason=review_policy_invalid base gate policy is invalid JSON: {exc}")
    if not isinstance(obj, dict):
        fail(1, "관측 불가: reason=review_policy_invalid base gate policy root must be a JSON object")
    extra = set(obj.keys()) - GATE_KEYS
    if extra:
        fail(1, "관측 불가: reason=review_policy_invalid base gate policy has unknown field(s)")
    schema_version = strict_identifier(obj.get("schema_version"))
    if schema_version != GATE_SCHEMA:
        fail(1, "관측 불가: reason=review_policy_invalid unsupported base gate schema_version")
    policy_val = strict_identifier(obj.get("policy"))
    if policy_val is None or policy_val.lower() != GATE_POLICY:
        fail(1, "관측 불가: reason=review_policy_invalid base gate policy does not enable recorded independent reviews")
    recorders = obj.get("allowed_recorders")
    if not isinstance(recorders, list) or len(recorders) == 0:
        fail(1, "관측 불가: reason=review_policy_invalid base gate policy has empty or invalid allowed_recorders")
    seen_recorders = set()
    clean_recorders = []
    for raw in recorders:
        recorder = strict_login(raw)
        if recorder is None:
            fail(1, "관측 불가: reason=review_policy_invalid base gate policy has invalid allowed_recorders")
        if recorder.lower() in seen_recorders:
            fail(1, "관측 불가: reason=review_policy_invalid base gate policy has duplicate allowed_recorders")
        seen_recorders.add(recorder.lower())
        clean_recorders.append(recorder)
    bases = obj.get("allowed_base_branches")
    if not isinstance(bases, list) or len(bases) == 0:
        fail(1, "관측 불가: reason=review_policy_invalid base gate policy has empty or invalid allowed_base_branches")
    clean_bases = []
    for raw in bases:
        if not valid_ref_identifier(raw):
            fail(1, "관측 불가: reason=review_policy_invalid base gate policy has invalid allowed_base_branches")
        clean_bases.append(raw)
    return {
        "schema_version": schema_version,
        "policy": policy_val.lower(),
        "allowed_recorders": clean_recorders,
        "allowed_base_branches": clean_bases,
    }


def parse_target_pr_comment_ref(ref, repo: str, pr_num: int):
    s = strict_url_identifier(ref)
    if s is None:
        return None
    repo_raw = strict_identifier(repo)
    if repo_raw is None:
        return None
    try:
        parsed = urllib.parse.urlsplit(s)
    except Exception:
        return None
    if parsed.scheme.lower() != "https" or parsed.netloc.lower() != "github.com":
        return None
    if parsed.query:
        return None
    parts = parsed.path.split("/")
    if len(parts) != 5 or parts[0] != "":
        return None
    _, owner, name, kind, pr_text = parts
    if kind != "pull":
        return None
    if f"{owner}/{name}".lower() != repo_raw.lower():
        return None
    if pr_text != str(pr_num):
        return None
    match = re.fullmatch(r"issuecomment-([1-9][0-9]*)", parsed.fragment)
    if not match:
        return None
    return int(match.group(1))


def validate_behavioral_evidence(evidence: dict):
    # Return a failure reason if GO lacks complete observed acceptance evidence
    # or falsification. Code notes are never accepted as pass evidence.
    code_notes = evidence.get("code_notes")
    if code_notes is not None and not (
        isinstance(code_notes, list) and all(is_non_empty_str(n) for n in code_notes)
    ):
        return "code_notes must be an array of non-empty strings"

    ev = evidence.get("acceptance_evidence")
    if not isinstance(ev, list) or len(ev) == 0:
        return "GO receipt requires non-empty acceptance_evidence"
    for item in ev:
        if not isinstance(item, dict) or set(item.keys()) - ACCEPTANCE_KEYS:
            return "acceptance_evidence item has invalid structure or unknown field"
        for req_key in ("criterion", "command", "observed_output"):
            if not is_non_empty_str(item.get(req_key)):
                return f"acceptance_evidence item missing {req_key}"
        st = item.get("status")
        if st not in ("met", "충족"):
            return "acceptance_evidence criterion is not met"
        env = item.get("environment")
        if env not in ("real", "실제", "substitute", "대체"):
            return "acceptance_evidence item has invalid environment"
        if env in ("substitute", "대체") and not is_non_empty_str(item.get("scope_note")):
            return "substitute environment evidence requires non-empty scope_note"

    fals = evidence.get("falsification")
    if not isinstance(fals, dict) or set(fals.keys()) != FALSIFICATION_KEYS:
        return "GO receipt requires falsification object with if_wrong_signal and observed"
    if not is_non_empty_str(fals.get("if_wrong_signal")) or not is_non_empty_str(fals.get("observed")):
        return "falsification requires non-empty if_wrong_signal and observed"
    return None


def validate_go_behavioral_evidence(
    receipt: dict,
    repo: str,
    pr_num: int,
    live_head: str,
    live_base_sha: str,
    live_base_ref: str,
    login: str,
    comments_by_id: dict,
):
    refs = receipt.get("evidence_refs")
    comment_ids = []
    if isinstance(refs, list):
        for ref in refs:
            cid = parse_target_pr_comment_ref(ref, repo, pr_num)
            if cid is not None:
                comment_ids.append(cid)
    distinct_ids = sorted(set(comment_ids))
    if not distinct_ids:
        return "GO receipt requires evidence_refs PR comment URL bound to this pull request"

    structured_ids = []
    for cid in distinct_ids:
        comment = comments_by_id.get(cid)
        if not isinstance(comment, dict):
            return "referenced PR comment not found"
        evidence, marked, dec_err = decode_evidence_comment(str(comment.get("body") or ""))
        if not marked:
            # Ordinary PR comment links may accompany the evidence reference.
            continue
        if dec_err is not None:
            return f"structured evidence PR comment invalid: {dec_err}"

        author = strict_login((comment.get("user") or {}).get("login"))
        trusted_login = strict_login(login)
        if author is None or trusted_login is None or author.lower() != trusted_login.lower():
            return "structured evidence PR comment author does not match trusted recorder"
        if parse_target_pr_comment_ref(comment.get("html_url"), repo, pr_num) != cid:
            return "structured evidence PR comment target does not match pull request"
        if strict_identifier(evidence.get("schema_version")) != EVIDENCE_SCHEMA:
            return "structured evidence schema_version is unsupported"

        ev_repo = strict_identifier(evidence.get("repository"))
        repo_id = strict_identifier(repo)
        if ev_repo is None or repo_id is None or ev_repo.lower() != repo_id.lower():
            return "structured evidence repository mismatch"
        ev_pr = evidence.get("pull_request")
        if not isinstance(ev_pr, int) or isinstance(ev_pr, bool) or ev_pr != pr_num:
            return "structured evidence pull_request mismatch"

        rec_head = str(receipt.get("head_sha") or "").lower()
        if (
            not is_full_sha(evidence.get("head_sha"))
            or evidence["head_sha"].lower() != live_head.lower()
            or evidence["head_sha"].lower() != rec_head
        ):
            return "structured evidence head_sha mismatch"
        rec_base = str(receipt.get("base_sha") or "").lower()
        if (
            not is_full_sha(evidence.get("base_sha"))
            or evidence["base_sha"].lower() != live_base_sha.lower()
            or evidence["base_sha"].lower() != rec_base
        ):
            return "structured evidence base_sha mismatch"
        ev_base_ref = strict_identifier(evidence.get("base_ref"))
        if (
            ev_base_ref is None
            or not valid_ref_identifier(ev_base_ref)
            or ev_base_ref != live_base_ref
            or ev_base_ref != str(receipt.get("base_ref") or "")
        ):
            return "structured evidence base_ref mismatch"
        ev_err = validate_behavioral_evidence(evidence)
        if ev_err is not None:
            return ev_err
        structured_ids.append(cid)

    if not structured_ids:
        return "GO receipt requires structured evidence PR comment bound to this pull request"
    if len(structured_ids) > 1:
        return "GO receipt requires exactly one structured evidence PR comment"
    return None


def decode_receipt(body: str):
    trimmed = (body or "").strip()
    if not trimmed.startswith(MARKER):
        return None, False, None
    raw = trimmed[len(MARKER):].strip()
    decoder = strict_decoder()
    try:
        obj, end_idx = decoder.raw_decode(raw, 0)
    except Exception as exc:
        return None, True, f"invalid JSON: {exc}"
    if raw[end_idx:].strip() != "":
        return None, True, "receipt contains trailing JSON"
    if not isinstance(obj, dict):
        return None, True, "receipt root must be JSON object"
    extra = set(obj.keys()) - ALLOWED_KEYS
    if extra:
        return None, True, "receipt has unknown field(s)"
    return obj, True, None


def decode_evidence_comment(body: str):
    normalized = (body or "").replace("\r\n", "\n").replace("\r", "\n")
    trimmed = normalized.strip()
    used_check_prefix = False
    if trimmed.startswith("## Check\n\n"):
        used_check_prefix = True
        trimmed = trimmed[len("## Check\n\n"):].strip()
    if not trimmed.startswith(EVIDENCE_MARKER):
        return None, False, None
    raw = trimmed[len(EVIDENCE_MARKER):].strip()
    decoder = strict_decoder()
    try:
        obj, end_idx = decoder.raw_decode(raw, 0)
    except Exception as exc:
        return None, True, f"invalid JSON: {exc}"
    trailing = raw[end_idx:]
    if trailing.strip() != "":
        # Accept the exact context trailer appended by
        # `gira ticket note --kind check --target pr`.
        if not (
            used_check_prefix
            and re.fullmatch(
                r"\n\nContext:\n- Ticket: #[0-9]+\n- Status: [^\n]*\n- Linked PR: (?:#[0-9]+|none)\n- Blockers: [^\n]*\n- Next: [^\n]*",
                trailing,
            )
        ):
            return None, True, "evidence contains trailing data"
    if not isinstance(obj, dict):
        return None, True, "evidence root must be JSON object"
    extra = set(obj.keys()) - EVIDENCE_ALLOWED_KEYS
    if extra:
        return None, True, "evidence has unknown field(s)"
    missing = EVIDENCE_REQUIRED_KEYS - set(obj.keys())
    if missing:
        return None, True, "evidence is missing required field(s)"
    return obj, True, None


def validate_receipt_history(repo: str, pr_num: int, allowed_recorders: set, login: str, receipt: dict) -> None:
    if strict_identifier(receipt.get("schema_version")) != SCHEMA:
        raise ValueError("unsupported schema_version")
    rec_repo = strict_identifier(receipt.get("repository"))
    repo_id = strict_identifier(repo)
    if rec_repo is None or repo_id is None or rec_repo.lower() != repo_id.lower():
        raise ValueError("repository mismatch")
    if not isinstance(receipt.get("pull_request"), int) or isinstance(receipt.get("pull_request"), bool) or receipt.get("pull_request") != pr_num:
        raise ValueError("pull_request mismatch")
    if not is_full_sha(receipt.get("head_sha")) or not is_full_sha(receipt.get("base_sha")):
        raise ValueError("head_sha or base_sha must be 40-char hex")
    if not valid_ref_identifier(receipt.get("base_ref")):
        raise ValueError("invalid base_ref")
    rec_login = strict_login(receipt.get("recorder"))
    trusted_login = strict_login(login)
    if (
        rec_login is None
        or trusted_login is None
        or rec_login.lower() != trusted_login.lower()
        or trusted_login.lower() not in allowed_recorders
    ):
        raise ValueError("untrusted recorder")
    if receipt.get("independent") is not True:
        raise ValueError("independent must be true")

    reviewer = receipt.get("reviewer")
    implementer = receipt.get("implementer")
    if not isinstance(reviewer, dict) or not isinstance(implementer, dict):
        raise ValueError("reviewer and implementer must be objects")
    if set(reviewer.keys()) - IDENTITY_KEYS or set(implementer.keys()) - IDENTITY_KEYS:
        raise ValueError("unknown identity fields")
    r_id_raw = reviewer.get("id")
    i_id_raw = implementer.get("id")
    r_kind = reviewer.get("kind")
    i_kind = implementer.get("kind")
    r_ref_raw = reviewer.get("run_ref")
    i_ref_raw = implementer.get("run_ref")
    r_id = strict_identifier(r_id_raw)
    i_id = strict_identifier(i_id_raw)
    r_ref = strict_identifier(r_ref_raw)
    i_ref = strict_identifier(i_ref_raw)
    if r_id is None or i_id is None:
        raise ValueError("invalid reviewer or implementer id")
    if r_ref is None or i_ref is None:
        raise ValueError("invalid reviewer or implementer run_ref")
    if r_id.lower() == i_id.lower():
        raise ValueError("reviewer and implementer IDs must be distinct")
    if r_kind not in ("human", "ai") or i_kind not in ("human", "ai"):
        raise ValueError("reviewer/implementer kind must be human or ai")
    if r_ref.lower() == i_ref.lower():
        raise ValueError("reviewer and implementer run_ref must be distinct")

    verdict = receipt.get("verdict")
    if verdict not in ("GO", "BLOCKED"):
        raise ValueError("verdict must be GO or BLOCKED")
    if not valid_evidence_refs(receipt.get("evidence_refs")):
        raise ValueError("evidence_refs must contain valid https URLs")
    if not non_empty_strings(receipt.get("limitations")):
        raise ValueError("limitations must be non-empty strings")

    findings = receipt.get("findings")
    if not isinstance(findings, list):
        raise ValueError("findings must be an array")
    seen_ids = set()
    has_open_blocking = False
    for f in findings:
        if not isinstance(f, dict) or set(f.keys()) - FINDING_KEYS:
            raise ValueError("invalid finding object")
        fid_raw = f.get("id")
        summary_raw = f.get("summary")
        sev = f.get("severity")
        st = f.get("status")
        fid = strict_identifier(fid_raw)
        if fid is None or not is_non_empty_str(summary_raw) or sev not in ("blocking", "non_blocking") or st not in ("open", "resolved"):
            raise ValueError("incomplete finding")
        if fid in seen_ids:
            raise ValueError("duplicate finding id")
        seen_ids.add(fid)
        if st == "resolved" and not valid_evidence_refs(f.get("evidence_refs")):
            raise ValueError("resolved finding requires valid https evidence_refs")
        if sev == "blocking" and st == "open":
            has_open_blocking = True
    if verdict == "GO" and has_open_blocking:
        raise ValueError("GO receipt cannot contain open blocking findings")
    if verdict == "BLOCKED" and not has_open_blocking:
        raise ValueError("BLOCKED receipt must contain an open blocking finding")

    supersedes = receipt.get("supersedes_review_ids")
    if supersedes is not None:
        if not isinstance(supersedes, list):
            raise ValueError("supersedes_review_ids must be an array")
        seen_sup = set()
        for sid in supersedes:
            if not isinstance(sid, int) or isinstance(sid, bool) or sid <= 0 or sid in seen_sup:
                raise ValueError("invalid or duplicate superseded review ID")
            seen_sup.add(sid)


repo, pr_arg, pr_path, cfg_path, policy_file, reviews_path, comments_path, base_policy = sys.argv[1:9]
if base_policy != "required_or_recorded_independent":
    raise SystemExit("unexpected base_policy")
pr_num = int(pr_arg)

pr_data = json.load(open(pr_path, encoding="utf-8"))
head_raw = (pr_data.get("head") or {}).get("sha")
base_obj = pr_data.get("base") or {}
base_sha_raw = base_obj.get("sha")
live_base_ref = base_obj.get("ref")
if (
    not isinstance(head_raw, str)
    or not SHA_RE.fullmatch(head_raw)
    or not isinstance(base_sha_raw, str)
    or not SHA_RE.fullmatch(base_sha_raw)
    or not valid_ref_identifier(live_base_ref)
):
    fail(1, "관측 불가: reason=review_evidence_unavailable live PR metadata invalid")
live_head = head_raw.lower()
live_base_sha = base_sha_raw.lower()

cfg_meta = json.load(open(cfg_path, encoding="utf-8"))
if cfg_meta.get("type") != "file" or cfg_meta.get("path") != policy_file or cfg_meta.get("encoding") != "base64":
    fail(1, f"관측 불가: reason=review_policy_invalid base policy file {policy_file} metadata invalid")
try:
    cfg_text = base64.b64decode("".join((cfg_meta.get("content") or "").split())).decode("utf-8")
except Exception:
    fail(1, f"관측 불가: reason=review_policy_invalid cannot decode base policy {policy_file}")

policy = parse_gate_policy(cfg_text)

allowed_recorders = {x.lower() for x in policy["allowed_recorders"]}
allowed_bases = set(policy["allowed_base_branches"])
if not allowed_recorders:
    fail(1, "관측 불가: reason=review_policy_invalid base gate policy has empty allowed_recorders")
if not allowed_bases:
    fail(1, "관측 불가: reason=review_policy_invalid base gate policy has empty allowed_base_branches")
if live_base_ref not in allowed_bases:
    fail(1, f"관측 불가: reason=review_required_but_absent PR base_ref={live_base_ref} is not in base-committed allowed_base_branches")

try:
    raw_reviews = json.load(open(reviews_path, encoding="utf-8"))
except Exception:
    fail(1, "관측 불가: invalid PR reviews JSON")

if isinstance(raw_reviews, list) and raw_reviews and all(isinstance(page, list) for page in raw_reviews):
    reviews = [item for page in raw_reviews for item in page]
elif isinstance(raw_reviews, list):
    reviews = raw_reviews
else:
    fail(1, "관측 불가: unexpected PR reviews structure")

try:
    raw_comments = json.load(open(comments_path, encoding="utf-8"))
except Exception:
    fail(1, "관측 불가: invalid PR comments JSON")

if isinstance(raw_comments, list) and raw_comments and all(isinstance(page, list) for page in raw_comments):
    comments = [item for page in raw_comments for item in page]
elif isinstance(raw_comments, list):
    comments = raw_comments
else:
    fail(1, "관측 불가: unexpected PR comments structure")

comments_by_id = {}
for c in comments:
    if not isinstance(c, dict):
        fail(1, "관측 불가: invalid PR comment record")
    cid = c.get("id")
    if not isinstance(cid, int) or isinstance(cid, bool) or cid <= 0:
        fail(1, "관측 불가: PR comment missing valid positive ID")
    if cid in comments_by_id:
        fail(1, "관측 불가: duplicate PR comment ID")
    comments_by_id[cid] = c

# Sort and validate relevant reviews (matching sortAndValidateFinishReviews).
ordered = []
seen_review_ids = set()
for r in reviews:
    if not isinstance(r, dict):
        fail(1, "관측 불가: invalid review record")
    state_raw = strict_identifier(r.get("state"))
    state = state_raw.upper() if state_raw is not None else ""
    body = str(r.get("body") or "")
    relevant = state in ("APPROVED", "CHANGES_REQUESTED", "DISMISSED") or body.strip().startswith(MARKER)
    if not relevant:
        ordered.append((False, None, 0, r))
        continue
    rid = r.get("id")
    if not isinstance(rid, int) or isinstance(rid, bool) or rid <= 0 or rid in seen_review_ids:
        fail(1, "관측 불가: reason=review_evidence_unavailable relevant review missing valid unique positive ID")
    seen_review_ids.add(rid)
    sub_raw = r.get("submitted_at")
    if not isinstance(sub_raw, str):
        fail(1, "관측 불가: reason=review_evidence_unavailable relevant review missing submitted_at")
    try:
        submitted = parse_rfc3339(sub_raw)
    except Exception:
        fail(1, "관측 불가: reason=review_evidence_unavailable relevant review has invalid submitted_at")
    ordered.append((True, submitted, rid, r))

ordered.sort(key=lambda item: (0 if item[0] else 1, item[1] or dt.datetime.min.replace(tzinfo=dt.timezone.utc), item[2]))
sorted_reviews = [item[3] for item in ordered]

# Check active CHANGES_REQUESTED reviews.
latest_native = {}
for r in sorted_reviews:
    state_raw = strict_identifier(r.get("state"))
    state = state_raw.upper() if state_raw is not None else ""
    if state not in ("APPROVED", "CHANGES_REQUESTED", "DISMISSED"):
        continue
    login = strict_login((r.get("user") or {}).get("login"))
    if login is None:
        if state == "CHANGES_REQUESTED":
            fail(3, "확인 안 됨: reason=review_changes_requested active CHANGES_REQUESTED review present")
        continue
    latest_native[login.lower()] = state
if any(st == "CHANGES_REQUESTED" for st in latest_native.values()):
    fail(3, "확인 안 됨: reason=review_changes_requested active CHANGES_REQUESTED review blocks merge")


# Evaluate recorded independent review receipts.
unresolved_findings = set()  # (recorder_lower, reviewer_id_lower, finding_id)
unresolved_malformed = {}    # review_id -> recorder_lower
latest_current = None
stale = False

for r in sorted_reviews:
    receipt, marked, dec_err = decode_receipt(r.get("body") or "")
    if not marked:
        continue
    login = strict_login((r.get("user") or {}).get("login"))
    if login is None:
        continue
    login_lower = login.lower()
    if login_lower not in allowed_recorders:
        continue
    rid = r.get("id")
    state_raw = strict_identifier(r.get("state"))
    r_state = state_raw.upper() if state_raw is not None else ""
    commit_raw = r.get("commit_id")
    r_commit = commit_raw.lower() if is_full_sha(commit_raw) else ""

    if r_state != "COMMENTED" or dec_err is not None:
        unresolved_malformed[rid] = login_lower
        latest_current = ("malformed", dec_err or f"review state must be COMMENTED, got {r_state}")
        continue
    try:
        validate_receipt_history(repo, pr_num, allowed_recorders, login, receipt)
    except ValueError as exc:
        unresolved_malformed[rid] = login_lower
        latest_current = ("malformed", str(exc))
        continue
    if r_commit != receipt["head_sha"].lower():
        unresolved_malformed[rid] = login_lower
        latest_current = ("malformed", "review commit_id does not match receipt head_sha")
        continue

    current = (
        receipt["head_sha"].lower() == live_head
        and receipt["base_sha"].lower() == live_base_sha
        and receipt["base_ref"] == live_base_ref
    )
    if not current:
        stale = True

    staged_malformed = dict(unresolved_malformed)
    staged_findings = set(unresolved_findings)
    invalid_sup = False
    for sid in receipt.get("supersedes_review_ids") or []:
        if staged_malformed.get(sid) != login_lower:
            invalid_sup = True
            break
    if invalid_sup:
        unresolved_malformed[rid] = login_lower
        latest_current = ("malformed", "supersedes_review_ids may only reference earlier malformed receipts from same recorder")
        continue
    for sid in receipt.get("supersedes_review_ids") or []:
        staged_malformed.pop(sid, None)

    reviewer_lower = receipt["reviewer"]["id"].lower()
    for f in receipt["findings"]:
        if f["severity"] != "blocking":
            continue
        fkey = (login_lower, reviewer_lower, f["id"])
        if f["status"] == "open":
            staged_findings.add(fkey)
        elif f["status"] == "resolved":
            if fkey not in staged_findings:
                unresolved_malformed[rid] = login_lower
                latest_current = ("malformed", f"resolution references no open finding: {f['id']}")
                invalid_sup = True
                break
            staged_findings.discard(fkey)
    if invalid_sup:
        continue

    unresolved_malformed = staged_malformed
    unresolved_findings = staged_findings
    if receipt["verdict"] == "BLOCKED":
        if current:
            latest_current = ("blocked", rid, login, receipt["reviewer"]["id"])
        continue
    if current:
        ev_err = validate_go_behavioral_evidence(
            receipt,
            repo,
            pr_num,
            live_head,
            live_base_sha,
            live_base_ref,
            login,
            comments_by_id,
        )
        if ev_err is not None:
            latest_current = ("evidence_blocked", rid, login, receipt["reviewer"]["id"], ev_err)
        else:
            latest_current = ("go", rid, login, receipt["reviewer"]["id"])

if unresolved_malformed:
    fail(1, f"관측 불가: reason=recorded_review_invalid unresolved malformed receipt(s) {sorted(unresolved_malformed.keys())}")
if unresolved_findings:
    ids = sorted(k[2] for k in unresolved_findings)
    fail(3, f"확인 안 됨: reason=recorded_review_blocked unresolved blocking finding(s): {','.join(display_identifier(i) for i in ids)}")
if latest_current and latest_current[0] == "go":
    _, rid, login, reviewer_id = latest_current
    fail(0, f"확인됨 review_id={rid} recorder={display_identifier(login)} reviewer={display_identifier(reviewer_id)} pr={pr_num} head={live_head} base={live_base_sha}")
if latest_current and latest_current[0] == "evidence_blocked":
    _, rid, login, reviewer_id, ev_err = latest_current
    fail(3, f"확인 안 됨 review_id={rid} recorder={display_identifier(login)} reviewer={display_identifier(reviewer_id)} pr={pr_num} head={live_head} reason={ev_err}")
if latest_current and latest_current[0] == "blocked":
    _, rid, login, reviewer_id = latest_current
    fail(3, f"확인 안 됨: reason=recorded_review_blocked review_id={rid} recorder={display_identifier(login)} reviewer={display_identifier(reviewer_id)} pr={pr_num} head={live_head}")
if stale:
    fail(1, f"관측 불가: reason=recorded_review_stale recorded review is stale for live head={live_head} base={live_base_sha}")
fail(1, f"관측 불가: reason=review_required_but_absent no valid gira:independent-review/v1 receipt for live head={live_head} base={live_base_sha}")
PY
