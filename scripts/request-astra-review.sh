#!/bin/sh
set -eu

# Request an Astra-backed review via herdr -> product-main.
# Direct Astra model invocation is disabled in this environment; never call
# model providers directly or add credentials in this script.
# Verdict vocabulary: 확인됨 | 확인 안 됨 | 관측 불가

usage() {
  cat >&2 <<'EOF'
Usage:
  scripts/request-astra-review.sh [--pr PR_OR_BRANCH] [--repo OWNER/REPO] [--target AGENT] [--dry-run] --scope SCOPE --acceptance SUMMARY
  scripts/request-astra-review.sh <pr-or-branch> <scope> <acceptance-summary>

Defaults:
  --target  ${ASTRA_REVIEW_TARGET:-product-main}
  --repo    auto-detected from git remote origin (OWNER/REPO)
  --pr      auto-detected from current git branch

Exit codes:
  0    request sent successfully (or printed in --dry-run)
  2    invalid usage or missing required field
  127  herdr command not found
  *    exact non-zero exit code returned by herdr agent prompt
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
      echo "missing value for ${flag}: got option ${val}" >&2
      usage
      exit 2
      ;;
  esac
}

TARGET="${ASTRA_REVIEW_TARGET:-product-main}"
REPO=""
PR=""
SCOPE=""
ACCEPTANCE=""
DRY_RUN=0

pos_count=0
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
      shift
      break
      ;;
    -*)
      echo "unknown option: $1" >&2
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
          echo "unexpected positional argument: $1" >&2
          usage
          exit 2
          ;;
      esac
      shift
      ;;
  esac
done

if [ -z "$REPO" ]; then
  origin_url="$(git remote get-url origin 2>/dev/null || true)"
  REPO="$(normalize_repo "$origin_url")"
fi
if [ -z "$PR" ]; then
  PR="$(git rev-parse --abbrev-ref HEAD 2>/dev/null || true)"
  if [ "$PR" = "HEAD" ]; then
    PR=""
  fi
fi

REPO="$(sanitize_one_line "$REPO")"
PR="$(sanitize_one_line "$PR")"
SCOPE="$(sanitize_one_line "$SCOPE")"
ACCEPTANCE="$(sanitize_one_line "$ACCEPTANCE")"
TARGET="$(sanitize_one_line "$TARGET")"

missing=""
[ -n "$REPO" ] || missing="$missing repo"
[ -n "$PR" ] || missing="$missing pr"
[ -n "$SCOPE" ] || missing="$missing scope"
[ -n "$ACCEPTANCE" ] || missing="$missing acceptance"
[ -n "$TARGET" ] || missing="$missing target"

if [ -n "$missing" ]; then
  echo "missing required field(s):$missing" >&2
  usage
  exit 2
fi

MSG="[ASTRA-REVIEW] repo=${REPO} pr=${PR} 범위=${SCOPE} 수용시험=${ACCEPTANCE} 판정어휘=확인됨|확인 안 됨|관측 불가"

if [ "$DRY_RUN" -eq 1 ]; then
  printf 'herdr agent prompt %s %s\n' "$TARGET" "$MSG"
  exit 0
fi

if ! command -v herdr >/dev/null 2>&1; then
  echo "error: herdr command not found; cannot deliver Astra review request" >&2
  exit 127
fi

set +e
herdr agent prompt "$TARGET" "$MSG"
rc=$?
set -e

if [ "$rc" -ne 0 ]; then
  echo "error: failed to deliver Astra review request to ${TARGET} (exit ${rc})" >&2
  exit "$rc"
fi

echo "sent Astra review request to ${TARGET}: repo=${REPO} pr=${PR}"
exit 0
