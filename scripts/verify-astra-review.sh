#!/bin/sh
set -eu

# Verify an Astra review verdict bound to the current PR head commit.
# Looks for PR comment markers:
#   ASTRA_VERDICT request_id=<id> head=<sha> 판정=확인됨|확인 안 됨
#
# Exit codes:
#   0  확인됨 (latest matching marker for current head)
#   1  관측 불가 (no matching marker, head mismatch, expired, or comments unreadable)
#   2  usage error
#   3  확인 안 됨 (latest matching marker for current head)

usage() {
  cat >&2 <<'EOF'
Usage:
  scripts/verify-astra-review.sh --pr PR_NUMBER [--repo OWNER/REPO] [--head SHA] [--request-id ID] [--comments-file PATH]

Defaults:
  --repo  auto-detected from git remote origin (OWNER/REPO)
  --head  auto-detected from git rev-parse HEAD

Exit codes:
  0  확인됨
  1  관측 불가 (no matching verdict, head mismatch, gh failure, or unreadable comments)
  2  usage error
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

PR=""
REPO=""
HEAD_SHA=""
REQUEST_ID=""
COMMENTS_FILE=""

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
      HEAD_SHA="$2"
      shift 2
      ;;
    --request-id)
      require_flag_value "$1" "$#" "${2-}"
      REQUEST_ID="$2"
      shift 2
      ;;
    --comments-file)
      require_flag_value "$1" "$#" "${2-}"
      COMMENTS_FILE="$2"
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

if [ -z "$PR" ]; then
  echo "missing required field: pr" >&2
  usage
  exit 2
fi
if [ -z "$REPO" ]; then
  origin_url="$(git remote get-url origin 2>/dev/null || true)"
  REPO="$(normalize_repo "$origin_url")"
fi
if [ -z "$HEAD_SHA" ]; then
  HEAD_SHA="$(git rev-parse HEAD 2>/dev/null || true)"
fi

if [ -z "$HEAD_SHA" ]; then
  echo "missing required field: head" >&2
  usage
  exit 2
fi
if [ -z "$COMMENTS_FILE" ] && [ -z "$REPO" ]; then
  echo "missing required field: repo" >&2
  usage
  exit 2
fi

if [ -n "$COMMENTS_FILE" ]; then
  if [ ! -r "$COMMENTS_FILE" ]; then
    echo "관측 불가: comments file not readable: ${COMMENTS_FILE}" >&2
    exit 1
  fi
  comments="$(cat "$COMMENTS_FILE")"
else
  if ! command -v gh >/dev/null 2>&1; then
    echo "관측 불가: gh command not found" >&2
    exit 1
  fi
  set +e
  comments="$(gh api "repos/${REPO}/issues/${PR}/comments" --paginate --jq '.[].body' 2>&1)"
  gh_rc=$?
  set -e
  if [ "$gh_rc" -ne 0 ]; then
    echo "관측 불가: failed to read PR comments (gh_exit=${gh_rc}): ${comments}" >&2
    exit 1
  fi
fi

# Find the latest ASTRA_VERDICT marker matching current head (and request_id if given).
verdict="$(printf '%s\n' "$comments" | awk -v target_head="$HEAD_SHA" -v target_req="$REQUEST_ID" '
  {
    line = $0
    sub(/\r$/, "", line)
    if (line !~ /^ASTRA_VERDICT[[:space:]]+/) next
    req = ""
    head = ""
    if (match(line, /request_id=[^[:space:]]+/)) {
      req = substr(line, RSTART + 11, RLENGTH - 11)
    }
    if (match(line, /head=[^[:space:]]+/)) {
      head = substr(line, RSTART + 5, RLENGTH - 5)
    }
    if (head != target_head) next
    if (target_req != "" && req != target_req) next
    if (line ~ /판정=확인됨([[:space:]]*$)/) {
      last = "확인됨"
      last_req = req
    } else if (line ~ /판정=확인 안 됨([[:space:]]*$)/) {
      last = "확인 안 됨"
      last_req = req
    }
  }
  END {
    if (last != "") print last "\t" last_req
  }
')"

if [ -z "$verdict" ]; then
  echo "관측 불가: no ASTRA_VERDICT matching head=${HEAD_SHA}"
  exit 1
fi

state="$(printf '%s' "$verdict" | cut -f1)"
matched_req="$(printf '%s' "$verdict" | cut -f2)"

case "$state" in
  "확인됨")
    echo "확인됨 request_id=${matched_req} pr=${PR} head=${HEAD_SHA}"
    exit 0
    ;;
  "확인 안 됨")
    echo "확인 안 됨 request_id=${matched_req} pr=${PR} head=${HEAD_SHA}"
    exit 3
    ;;
  *)
    echo "관측 불가: unrecognized verdict state"
    exit 1
    ;;
esac
