#!/bin/sh
set -eu

# Send an Astra review request via herdr -> product-main.
# Contract: request ONLY sends. It never emits review-verdict words on stdout
# or stderr. Use scripts/verify-astra-review.sh as the merge gate.

usage() {
  cat >&2 <<'EOF'
Usage:
  scripts/request-astra-review.sh --pr PR_NUMBER [--repo OWNER/REPO] [--head SHA40] [--request-id ID] [--target AGENT] [--dry-run] --scope SCOPE --acceptance SUMMARY
  scripts/request-astra-review.sh <pr-number> <scope> <acceptance-summary>

Defaults:
  --target      ${ASTRA_REVIEW_TARGET:-product-main}
  --repo        auto-detected from git remote origin (OWNER/REPO)
  --head        auto-detected from git rev-parse HEAD (40-char hex SHA)
  --request-id  auto-generated from repo/pr/head/UTC timestamp

Exit codes:
  0  sent (NOT a merge gate pass) or --dry-run preview
  1  unavailable (herdr missing, session missing, or delivery failure)
  2  usage or validation error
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

sanitize_one_line() {
  printf '%s' "$1" | tr '\r\n' '  ' | sed 's/[[:space:]][[:space:]]*/ /g; s/^ //; s/ $//'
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

TARGET="${ASTRA_REVIEW_TARGET:-product-main}"
REPO=""
PR=""
HEAD_SHA=""
REQUEST_ID=""
SCOPE=""
ACCEPTANCE=""
DRY_RUN=0

pos_count=0
end_opts=0
while [ $# -gt 0 ]; do
  if [ "$end_opts" -eq 1 ]; then
    pos_count=$((pos_count + 1))
    case "$pos_count" in
      1) PR="$1" ;;
      2) SCOPE="$1" ;;
      3) ACCEPTANCE="$1" ;;
      *)
        echo "unexpected positional argument: $1" >&2
        usage
        exit 2
        ;;
    esac
    shift
    continue
  fi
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
      HEAD_SHA="$2"
      shift 2
      ;;
    --request-id)
      require_flag_value "$1" "$#" "${2-}"
      REQUEST_ID="$2"
      shift 2
      ;;
    --target)
      require_flag_value "$1" "$#" "${2-}"
      TARGET="$2"
      shift 2
      ;;
    --scope)
      require_flag_value "$1" "$#" "${2-}"
      SCOPE="$2"
      shift 2
      ;;
    --acceptance)
      require_flag_value "$1" "$#" "${2-}"
      ACCEPTANCE="$2"
      shift 2
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    --)
      end_opts=1
      shift
      ;;
    -*)
      echo "unknown option" >&2
      usage
      exit 2
      ;;
    *)
      pos_count=$((pos_count + 1))
      case "$pos_count" in
        1) PR="$1" ;;
        2) SCOPE="$1" ;;
        3) ACCEPTANCE="$1" ;;
        *)
          echo "unexpected positional argument" >&2
          usage
          exit 2
          ;;
      esac
      shift
      ;;
  esac
done

# Single-line identifiers must never carry LF/CR: reject before any external
# call or output, without echoing raw caller input.
if has_line_break "$REPO" || has_line_break "$PR" || has_line_break "$HEAD_SHA" || has_line_break "$REQUEST_ID" || has_line_break "$TARGET"; then
  echo "invalid option value: embedded line break" >&2
  exit 2
fi

if [ -z "$REPO" ]; then
  origin_url="$(git remote get-url origin 2>/dev/null || true)"
  REPO="$(normalize_repo "$origin_url")"
fi
if [ -z "$HEAD_SHA" ]; then
  HEAD_SHA="$(git rev-parse HEAD 2>/dev/null || true)"
fi
if has_line_break "$REPO" || has_line_break "$HEAD_SHA"; then
  echo "invalid option value: embedded line break" >&2
  exit 2
fi

REPO="$(sanitize_one_line "$REPO")"
PR="$(sanitize_one_line "$PR")"
HEAD_SHA="$(printf '%s' "$HEAD_SHA" | tr 'A-F' 'a-f')"
SCOPE="$(sanitize_one_line "$SCOPE")"
ACCEPTANCE="$(sanitize_one_line "$ACCEPTANCE")"
TARGET="$(sanitize_one_line "$TARGET")"

if [ -z "$REQUEST_ID" ] && [ -n "$REPO" ] && [ -n "$PR" ] && [ -n "$HEAD_SHA" ]; then
  if matches_ere "$REPO" '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$' &&
     matches_ere "$PR" '^[0-9]+$' &&
     matches_ere "$HEAD_SHA" '^[0-9a-f]{40}$'; then
    repo_slug="$(printf '%s' "$REPO" | tr '/.' '--')"
    short_head="$(printf '%s' "$HEAD_SHA" | cut -c1-12)"
    ts="$(date -u +%Y%m%dT%H%M%SZ)"
    REQUEST_ID="${repo_slug}-pr${PR}-${short_head}-${ts}"
  fi
fi

missing=""
[ -n "$REPO" ] || missing="$missing repo"
[ -n "$PR" ] || missing="$missing pr"
[ -n "$HEAD_SHA" ] || missing="$missing head"
[ -n "$REQUEST_ID" ] || missing="$missing request_id"
[ -n "$SCOPE" ] || missing="$missing scope"
[ -n "$ACCEPTANCE" ] || missing="$missing acceptance"
[ -n "$TARGET" ] || missing="$missing target"

if [ -n "$missing" ]; then
  echo "missing required field(s):$missing" >&2
  usage
  exit 2
fi

# Strict format validation so caller inputs cannot break contract lines.
if ! matches_ere "$PR" '^[0-9]+$'; then
  echo "invalid --pr: must be numeric PR number" >&2
  exit 2
fi
if ! matches_ere "$REPO" '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$'; then
  echo "invalid --repo: must match OWNER/REPO" >&2
  exit 2
fi
if ! matches_ere "$HEAD_SHA" '^[0-9a-f]{40}$'; then
  echo "invalid --head: must be full 40-char hex SHA" >&2
  exit 2
fi
if ! matches_ere "$REQUEST_ID" '^[A-Za-z0-9._-]{1,128}$'; then
  echo "invalid --request-id: allowed chars [A-Za-z0-9._-] (1..128)" >&2
  exit 2
fi
if ! matches_ere "$TARGET" '^[A-Za-z0-9._:@-]+$'; then
  echo "invalid --target: unsupported characters" >&2
  exit 2
fi

MSG="[ASTRA-REVIEW] request_id=${REQUEST_ID} repo=${REPO} pr=${PR} head=${HEAD_SHA} 범위=${SCOPE} 수용시험=${ACCEPTANCE}"

if [ "$DRY_RUN" -eq 1 ]; then
  printf 'DRY_RUN request_id=%s repo=%s pr=%s head=%s target=%s\n' "$REQUEST_ID" "$REPO" "$PR" "$HEAD_SHA" "$TARGET"
  exit 0
fi

if ! command -v herdr >/dev/null 2>&1; then
  echo "error: herdr command not found (cannot deliver review request)" >&2
  exit 1
fi

set +e
herdr agent prompt "$TARGET" "$MSG" >/dev/null 2>&1
rc=$?
set -e

if [ "$rc" -ne 0 ]; then
  # Never echo raw reviewer/herdr output to stderr (it may contain verdict text).
  echo "error: review request delivery failed (target=${TARGET} herdr_exit=${rc})" >&2
  exit 1
fi

printf 'REQUEST_SENT request_id=%s repo=%s pr=%s head=%s\n' "$REQUEST_ID" "$REPO" "$PR" "$HEAD_SHA"
exit 0
