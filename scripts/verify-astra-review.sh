#!/bin/sh
set -eu

# Verify an Astra review verdict bound to the LIVE remote PR head commit.
# Looks for exact full-line PR comment markers from allowlisted authors within
# the freshness window:
#   ASTRA_VERDICT request_id=<id> head=<40-char-sha> 판정=확인됨|확인 안 됨
#
# Exit codes:
#   0  확인됨 (latest valid matching marker for live remote PR head)
#   1  관측 불가 (no valid marker, head mismatch, expired, untrusted author, gh error)
#   2  usage or validation error
#   3  확인 안 됨 (latest valid matching marker for live remote PR head)

usage() {
  cat >&2 <<'EOF'
Usage:
  scripts/verify-astra-review.sh --pr PR_NUMBER [--repo OWNER/REPO] [--head SHA40] [--request-id ID] [--allowed-authors CSV] [--max-age-hours HOURS]

Defaults:
  --repo             auto-detected from git remote origin (OWNER/REPO)
  --allowed-authors  ${ASTRA_ALLOWED_AUTHORS:-StatPan,github-actions[bot]}
  --max-age-hours    ${ASTRA_MAX_AGE_HOURS:-24}

Note:
  Always queries live remote PR head via GitHub API. If --head is supplied,
  it must match the live remote PR head exactly or verification fails with 1.

Exit codes:
  0  확인됨
  1  관측 불가
  2  usage or validation error
  3  확인 안 됨
EOF
}

normalize_repo() {
  raw="$1"
  raw="${raw%.git}"
  case "$raw" in
    git@github.com:*)
      printf '%s\n' "${raw#git@github.com:}"
      ;;
    ssh://git@github.com/*)
      printf '%s\n' "${raw#ssh://git@github.com/}"
      ;;
    https://github.com/*)
      printf '%s\n' "${raw#https://github.com/}"
      ;;
    http://github.com/*)
      printf '%s\n' "${raw#http://github.com/}"
      ;;
    */*)
      printf '%s\n' "$raw"
      ;;
    *)
      printf ''
      ;;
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
      echo "missing value for ${flag}: got option ${val}" >&2
      usage
      exit 2
      ;;
  esac
}

matches_ere() {
  printf '%s\n' "$1" | grep -Eq "$2"
}

PR=""
REPO=""
EXPECTED_HEAD=""
REQUEST_ID=""
ALLOWED_AUTHORS="${ASTRA_ALLOWED_AUTHORS:-StatPan,github-actions[bot]}"
MAX_AGE_HOURS="${ASTRA_MAX_AGE_HOURS:-24}"

while [ $# -gt 0 ]; do
  case "$1" in
    -h|--help)
      usage
      exit 0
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
    --request-id)
      require_flag_value "$1" "$#" "${2-}"
      REQUEST_ID="$2"
      shift 2
      ;;
    --allowed-authors)
      require_flag_value "$1" "$#" "${2-}"
      ALLOWED_AUTHORS="$2"
      shift 2
      ;;
    --max-age-hours)
      require_flag_value "$1" "$#" "${2-}"
      MAX_AGE_HOURS="$2"
      shift 2
      ;;
    -*)
      echo "unknown option: $1" >&2
      usage
      exit 2
      ;;
    *)
      echo "unexpected positional argument: $1" >&2
      usage
      exit 2
      ;;
  esac
done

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
if [ -n "$REQUEST_ID" ] && ! matches_ere "$REQUEST_ID" '^[A-Za-z0-9._-]{1,128}$'; then
  echo "invalid --request-id: allowed chars [A-Za-z0-9._-] (1..128)" >&2
  exit 2
fi
if ! matches_ere "$MAX_AGE_HOURS" '^[1-9][0-9]*$'; then
  echo "invalid --max-age-hours: must be positive integer" >&2
  exit 2
fi

if ! command -v gh >/dev/null 2>&1; then
  echo "관측 불가: gh command not found" >&2
  exit 1
fi
if ! command -v python3 >/dev/null 2>&1; then
  echo "관측 불가: python3 command not found" >&2
  exit 1
fi

set +e
remote_head="$(gh api "repos/${REPO}/pulls/${PR}" --jq '.head.sha' 2>/dev/null)"
head_rc=$?
set -e
if [ "$head_rc" -ne 0 ]; then
  echo "관측 불가: failed to query live PR head (gh_exit=${head_rc})" >&2
  exit 1
fi
remote_head="$(printf '%s' "$remote_head" | tr -d '\r\n' | tr 'A-F' 'a-f')"
if ! matches_ere "$remote_head" '^[0-9a-f]{40}$'; then
  echo "관측 불가: remote PR head is not a valid 40-char SHA" >&2
  exit 1
fi

if [ -n "$EXPECTED_HEAD" ] && [ "$EXPECTED_HEAD" != "$remote_head" ]; then
  echo "관측 불가: supplied head=${EXPECTED_HEAD} does not match live PR head=${remote_head}"
  exit 1
fi

TMP_COMMENTS="$(mktemp)"
trap 'rm -f "$TMP_COMMENTS"' EXIT

set +e
gh api "repos/${REPO}/issues/${PR}/comments" --paginate > "$TMP_COMMENTS" 2>/dev/null
comments_rc=$?
set -e
if [ "$comments_rc" -ne 0 ]; then
  echo "관측 불가: failed to read PR comments (gh_exit=${comments_rc})" >&2
  exit 1
fi

python3 - "$TMP_COMMENTS" "$remote_head" "$REQUEST_ID" "$ALLOWED_AUTHORS" "$MAX_AGE_HOURS" "$PR" <<'PY'
import datetime as dt
import json
import re
import sys

comments_path, live_head, target_req, authors_csv, max_age_str, pr_num = sys.argv[1:7]
allowed_authors = {a.strip() for a in authors_csv.split(",") if a.strip()}
max_age = dt.timedelta(hours=int(max_age_str))
future_skew = dt.timedelta(minutes=5)
now = dt.datetime.now(dt.timezone.utc)

raw = open(comments_path, encoding="utf-8").read()
decoder = json.JSONDecoder()
idx = 0
length = len(raw)
comments = []
try:
    while idx < length:
        while idx < length and raw[idx].isspace():
            idx += 1
        if idx >= length:
            break
        chunk, next_idx = decoder.raw_decode(raw, idx)
        if not isinstance(chunk, list):
            raise ValueError("expected JSON array of comments")
        comments.extend(chunk)
        idx = next_idx
except Exception:
    print("관측 불가: invalid PR comments JSON", file=sys.stderr)
    sys.exit(1)

marker_re = re.compile(
    r"^ASTRA_VERDICT request_id=([A-Za-z0-9._-]{1,128}) head=([0-9a-fA-F]{40}) 판정=(확인됨|확인 안 됨)$"
)

last_state = None
last_req = None

for comment in comments:
    if not isinstance(comment, dict):
        continue
    user = comment.get("user") or {}
    author = user.get("login")
    if author not in allowed_authors:
        continue
    created_raw = comment.get("created_at")
    if not isinstance(created_raw, str):
        continue
    try:
        created_at = dt.datetime.fromisoformat(created_raw.replace("Z", "+00:00"))
        if created_at.tzinfo is None:
            continue
    except ValueError:
        continue
    age = now - created_at
    if age > max_age or age < -future_skew:
        continue
    body = comment.get("body")
    if not isinstance(body, str):
        continue
    for raw_line in body.replace("\r\n", "\n").split("\n"):
        line = raw_line.rstrip("\r")
        match = marker_re.fullmatch(line)
        if not match:
            continue
        req_id, head_sha, state = match.groups()
        if head_sha.lower() != live_head:
            continue
        if target_req and req_id != target_req:
            continue
        last_state = state
        last_req = req_id

if last_state == "확인됨":
    print(f"확인됨 request_id={last_req} pr={pr_num} head={live_head}")
    sys.exit(0)
if last_state == "확인 안 됨":
    print(f"확인 안 됨 request_id={last_req} pr={pr_num} head={live_head}")
    sys.exit(3)

print(f"관측 불가: no valid fresh ASTRA_VERDICT for live head={live_head}")
sys.exit(1)
PY
