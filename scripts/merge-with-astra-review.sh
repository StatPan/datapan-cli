#!/bin/sh
set -eu

# Code-enforced merge wrapper: immediately re-verifies the independent review
# receipt on the live PR head commit, then pins gh pr merge to that exact SHA.

usage() {
  cat >&2 <<'EOF'
Usage:
  scripts/merge-with-astra-review.sh --pr PR_NUMBER [--repo OWNER/REPO] [--method squash|merge|rebase] [--dry-run]

Exit codes:
  0  verified and merged (or --dry-run preview after verification)
  1  unavailable (verification unavailable / stale / malformed / policy error)
  2  usage or validation error
  3  blocked (review findings or CHANGES_REQUESTED)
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
  flag="$1"; count="$2"; val="${3-}"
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

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname "$0")" && pwd)"
VERIFY="${SCRIPT_DIR}/verify-astra-review.sh"

PR=""
REPO=""
METHOD="squash"
DRY_RUN=0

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
    --method)
      require_flag_value "$1" "$#" "${2-}"
      METHOD="$2"
      shift 2
      ;;
    --dry-run)
      DRY_RUN=1
      shift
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

if [ -z "$REPO" ]; then
  origin_url="$(git remote get-url origin 2>/dev/null || true)"
  REPO="$(normalize_repo "$origin_url")"
fi
if [ -z "$PR" ] || [ -z "$REPO" ]; then
  echo "missing required field: pr/repo" >&2
  usage
  exit 2
fi
printf '%s\n' "$PR" | grep -Eq '^[0-9]+$' || { echo "invalid --pr" >&2; exit 2; }
printf '%s\n' "$REPO" | grep -Eq '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$' || { echo "invalid --repo" >&2; exit 2; }
case "$METHOD" in
  squash|merge|rebase) ;;
  *) echo "invalid --method: must be squash, merge, or rebase" >&2; exit 2 ;;
esac

if ! command -v gh >/dev/null 2>&1; then
  echo "관측 불가: gh command not found" >&2
  exit 1
fi

set +e
live_head="$(gh api "repos/${REPO}/pulls/${PR}" --jq '.head.sha' 2>/dev/null)"
head_rc=$?
set -e
if [ "$head_rc" -ne 0 ]; then
  echo "관측 불가: failed to query live PR head" >&2
  exit 1
fi
live_head="$(printf '%s' "$live_head" | tr -d '\r\n' | tr 'A-F' 'a-f')"
printf '%s\n' "$live_head" | grep -Eq '^[0-9a-f]{40}$' || { echo "관측 불가: invalid live PR head SHA" >&2; exit 1; }

# Pre-merge re-verification pinned to live_head.
set +e
"$VERIFY" --repo "$REPO" --pr "$PR" --head "$live_head"
ver_rc=$?
set -e
if [ "$ver_rc" -ne 0 ]; then
  exit "$ver_rc"
fi

if [ "$DRY_RUN" -eq 1 ]; then
  if [ "$METHOD" = "rebase" ]; then
    echo "DRY_RUN gh pr merge ${PR} --repo ${REPO} --${METHOD} --delete-branch --match-head-commit ${live_head}"
  else
    echo "DRY_RUN gh pr merge ${PR} --repo ${REPO} --${METHOD} --delete-branch --match-head-commit ${live_head} --body \"Verified-by: scripts/verify-astra-review.sh (head=${live_head})\""
  fi
  exit 0
fi

if [ "$METHOD" = "rebase" ]; then
  exec gh pr merge "$PR" --repo "$REPO" "--${METHOD}" --delete-branch --match-head-commit "$live_head"
fi
exec gh pr merge "$PR" --repo "$REPO" "--${METHOD}" --delete-branch --match-head-commit "$live_head" --body "Verified-by: scripts/verify-astra-review.sh (head=${live_head})"
