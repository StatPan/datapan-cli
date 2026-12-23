#!/bin/sh
set -eu

# Code-enforced merge wrapper: re-verifies the independent review receipt on
# the live remote PR head/base, resolves the linked ticket from the remote PR,
# and delegates the merge to `gira ticket finish --expect-head <FULL>`, which
# re-reads the immutable base review policy and pins the reviewed head.

usage() {
  cat >&2 <<'EOF'
Usage:
  scripts/merge-with-astra-review.sh --pr PR_NUMBER [--repo OWNER/REPO] [--method squash] [--dry-run]

Exit codes:
  0  delegated finish succeeded (or --dry-run preview after verification)
  1  unavailable (verification unavailable / stale / malformed / policy error / no unique linked ticket)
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

SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname "$0")" && pwd)"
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

if has_line_break "$PR" || has_line_break "$REPO" || has_line_break "$METHOD"; then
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
matches_ere "$PR" '^[0-9]+$' || { echo "invalid --pr" >&2; exit 2; }
matches_ere "$REPO" '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$' || { echo "invalid --repo" >&2; exit 2; }
case "$METHOD" in
  squash) ;;
  *) echo "invalid --method: gira ticket finish only supports squash" >&2; exit 2 ;;
esac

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
live_head="$(gh api "repos/${REPO}/pulls/${PR}" --jq '.head.sha' 2>/dev/null)"
head_rc=$?
set -e
if [ "$head_rc" -ne 0 ]; then
  echo "관측 불가: failed to query live PR head" >&2
  exit 1
fi
if has_line_break "$live_head"; then
  echo "관측 불가: invalid live PR head SHA" >&2
  exit 1
fi
live_head="$(printf '%s' "$live_head" | tr 'A-F' 'a-f')"
matches_ere "$live_head" '^[0-9a-f]{40}$' || { echo "관측 불가: invalid live PR head SHA" >&2; exit 1; }

# Pre-merge re-verification pinned to live_head.
set +e
"$VERIFY" --repo "$REPO" --pr "$PR" --head "$live_head"
ver_rc=$?
set -e
if [ "$ver_rc" -ne 0 ]; then
  exit "$ver_rc"
fi

# Bind to the exact single closing issue reference of this remote PR.
set +e
gh pr view "$PR" --repo "$REPO" --json closingIssuesReferences > "${TMP_DIR}/closing.json" 2>/dev/null
closing_rc=$?
set -e
if [ "$closing_rc" -ne 0 ]; then
  echo "관측 불가: failed to query remote closing issue references (gh_exit=${closing_rc})" >&2
  exit 1
fi

set +e
ticket_out="$(python3 - "${TMP_DIR}/closing.json" "$REPO" <<'PY'
import json, re, sys
try:
    data = json.load(open(sys.argv[1], encoding="utf-8"))
except Exception:
    sys.exit(10)
repo = sys.argv[2].lower()
refs = data.get("closingIssuesReferences") if isinstance(data, dict) else None
if not isinstance(refs, list) or len(refs) != 1:
    sys.exit(11)
item = refs[0]
if not isinstance(item, dict):
    sys.exit(12)
target = item.get("repository")
full = ""
if isinstance(target, dict):
    raw_full = target.get("nameWithOwner") or target.get("full_name") or ""
    full = raw_full if isinstance(raw_full, str) else ""
    if not full:
        owner_raw = ((target.get("owner") or {}) if isinstance(target.get("owner"), dict) else {}).get("login")
        name_raw = target.get("name")
        if isinstance(owner_raw, str) and isinstance(name_raw, str):
            full = f"{owner_raw}/{name_raw}"
if not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", full) or full.lower() != repo:
    sys.exit(13)
number = item.get("number")
if not isinstance(number, int) or isinstance(number, bool) or number <= 0:
    sys.exit(14)
print(number)
PY
)"
ticket_rc=$?
set -e
if [ "$ticket_rc" -ne 0 ]; then
  echo "관측 불가: remote PR has no unique closing issue reference in ${REPO}" >&2
  exit 1
fi
TICKET="$(printf '%s' "$ticket_out" | tr -d '\r\n')"
printf '%s\n' "$TICKET" | grep -Eq '^[1-9][0-9]*$' || { echo "관측 불가: invalid linked ticket number" >&2; exit 1; }

if ! command -v gira >/dev/null 2>&1; then
  echo "관측 불가: gira command not found" >&2
  exit 1
fi

rc=0
if [ "$DRY_RUN" -eq 1 ]; then
  gira ticket finish "$TICKET" --repo "$REPO" --expect-head "$live_head" --dry-run || rc=$?
else
  gira ticket finish "$TICKET" --repo "$REPO" --expect-head "$live_head" --apply || rc=$?
fi
exit "$rc"
