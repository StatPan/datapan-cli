#!/bin/sh
set -eu

# Fail-closed stale-base policy guard for pull requests.
# Ensures the PR base commit carries the exact same gate policy files as the
# live target branch tip (preventing old-base PRs from bypassing newly added
# or tightened review gates).
#
# Exit codes:
#   0  base policy files exist and match target branch tip
#   1  stale/missing/unreadable policy file (block merge)
#   2  usage or validation error

usage() {
  cat >&2 <<'EOF'
Usage:
  scripts/check-stale-base-policy.sh --base-sha SHA40 [--base-ref REF] [--base-tip REF_OR_SHA]

Defaults:
  --base-ref  main
  --base-tip  origin/<base-ref>

Policy files verified:
  config/independent-review-gate.v1.json
  .gira/config.yaml

Exit codes:
  0  current (all policy files match target branch tip)
  1  stale or missing policy file
  2  usage or validation error
EOF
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

BASE_SHA=""
BASE_REF="main"
BASE_TIP=""

while [ $# -gt 0 ]; do
  case "$1" in
    -h|--help)
      usage
      exit 2
      ;;
    --base-sha)
      require_flag_value "$1" "$#" "${2-}"
      BASE_SHA="$2"
      shift 2
      ;;
    --base-ref)
      require_flag_value "$1" "$#" "${2-}"
      BASE_REF="$2"
      shift 2
      ;;
    --base-tip)
      require_flag_value "$1" "$#" "${2-}"
      BASE_TIP="$2"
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

if [ -z "$BASE_SHA" ]; then
  echo "missing required field: --base-sha" >&2
  usage
  exit 2
fi

BASE_SHA="$(printf '%s' "$BASE_SHA" | tr 'A-F' 'a-f')"
if ! printf '%s\n' "$BASE_SHA" | grep -Eq '^[0-9a-f]{40}$'; then
  echo "invalid --base-sha: must be full 40-char hex SHA" >&2
  exit 2
fi

if [ -z "$BASE_TIP" ]; then
  BASE_TIP="origin/${BASE_REF}"
fi

POLICY_FILES="config/independent-review-gate.v1.json .gira/config.yaml"

for file in $POLICY_FILES; do
  if ! tip_oid="$(git rev-parse --verify "${BASE_TIP}:${file}" 2>/dev/null)"; then
    echo "STALE_BASE_POLICY: ${file} missing at target branch tip ${BASE_REF} (${BASE_TIP})" >&2
    exit 1
  fi
  if ! base_oid="$(git rev-parse --verify "${BASE_SHA}:${file}" 2>/dev/null)"; then
    echo "STALE_BASE_POLICY: ${file} missing at PR base ${BASE_SHA} (present at ${BASE_REF} ${BASE_TIP}); update PR branch before merge" >&2
    exit 1
  fi
  if [ "$base_oid" != "$tip_oid" ]; then
    echo "STALE_BASE_POLICY: ${file} differs between PR base ${BASE_SHA} and ${BASE_REF} ${BASE_TIP}; update PR branch before merge" >&2
    exit 1
  fi
done

printf 'BASE_POLICY_CURRENT base_sha=%s base_ref=%s\n' "$BASE_SHA" "$BASE_REF"
exit 0
