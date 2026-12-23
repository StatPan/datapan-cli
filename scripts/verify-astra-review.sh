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
  - Always reads policy from the immutable PR base commit (.gira/config.yaml
    or .gira/config.toml), never from local checkout or PR head.
  - Always queries live remote PR head SHA, base SHA, and base ref.
  - Evaluates GitHub PR reviews (state=COMMENTED) beginning with:
      <!-- gira:independent-review/v1 -->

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

matches_ere() {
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
  echo "관측 불가: failed to query live PR metadata (gh_exit=${pr_rc})" >&2
  exit 1
fi

set +e
base_sha="$(python3 - "${TMP_DIR}/pr.json" "$EXPECTED_HEAD" <<'PY'
import json, re, sys
pr_path, exp_head = sys.argv[1:3]
data = json.load(open(pr_path, encoding="utf-8"))
head = ((data.get("head") or {}).get("sha") or "").strip().lower()
base = (data.get("base") or {})
base_sha = (base.get("sha") or "").strip().lower()
base_ref = (base.get("ref") or "").strip()
sha_re = re.compile(r"^[0-9a-f]{40}$")
if not sha_re.fullmatch(head) or not sha_re.fullmatch(base_sha) or not base_ref:
    print("INVALID_PR_META", file=sys.stderr)
    sys.exit(10)
if exp_head and exp_head != head:
    print(f"HEAD_MISMATCH:{exp_head}:{head}", file=sys.stderr)
    sys.exit(11)
print(base_sha)
PY
)"
meta_rc=$?
set -e
if [ "$meta_rc" -ne 0 ]; then
  echo "관측 불가: live PR metadata invalid or --head does not match live head" >&2
  exit 1
fi

# Read policy strictly from immutable base commit (never local checkout or PR head).
# Only fall back from .gira/config.yaml to .gira/config.toml on HTTP 404.
POLICY_FILE=""
for candidate in ".gira/config.yaml" ".gira/config.toml"; do
  set +e
  gh api "repos/${REPO}/contents/${candidate}" --method GET -f "ref=${base_sha}" > "${TMP_DIR}/cfg.json" 2>"${TMP_DIR}/cfg.err"
  cfg_rc=$?
  set -e
  if [ "$cfg_rc" -eq 0 ]; then
    POLICY_FILE="$candidate"
    break
  fi
  if grep -Eqi '(http 404|404 not found|"status"[[:space:]]*:[[:space:]]*"404")' "${TMP_DIR}/cfg.err" "${TMP_DIR}/cfg.json" 2>/dev/null; then
    continue
  fi
  echo "관측 불가: failed to read base policy ${candidate} at ref=${base_sha} (gh_exit=${cfg_rc})" >&2
  exit 1
done
if [ -z "$POLICY_FILE" ]; then
  echo "관측 불가: base commit ${base_sha} has no readable .gira/config.yaml or .gira/config.toml" >&2
  exit 1
fi

set +e
gh api "repos/${REPO}/pulls/${PR}/reviews" --paginate --slurp > "${TMP_DIR}/reviews.json" 2>/dev/null
rev_rc=$?
set -e
if [ "$rev_rc" -ne 0 ]; then
  echo "관측 불가: failed to read PR reviews (gh_exit=${rev_rc})" >&2
  exit 1
fi

python3 - "$REPO" "$PR" "${TMP_DIR}/pr.json" "${TMP_DIR}/cfg.json" "$POLICY_FILE" "${TMP_DIR}/reviews.json" <<'PY'
import base64
import datetime as dt
import json
import re
import sys
import urllib.parse

MARKER = "<!-- gira:independent-review/v1 -->"
SCHEMA = "gira-independent-review/v1"
SHA_RE = re.compile(r"^[0-9a-fA-F]{40}$")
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
    "acceptance_evidence",
    "falsification",
    "code_notes",
}
IDENTITY_KEYS = {"id", "kind", "run_ref"}
FINDING_KEYS = {"id", "severity", "status", "summary", "evidence_refs"}
ACCEPTANCE_KEYS = {"criterion", "command", "observed_output", "status", "environment", "scope_note"}
FALSIFICATION_KEYS = {"if_wrong_signal", "observed"}


def fail(code: int, msg: str) -> None:
    print(msg)
    sys.exit(code)


def parse_rfc3339(raw: str) -> dt.datetime:
    val = raw.strip()
    if val.endswith("Z"):
        val = val[:-1] + "+00:00"
    parsed = dt.datetime.fromisoformat(val)
    if parsed.tzinfo is None:
        raise ValueError("missing timezone")
    return parsed


def is_full_sha(val) -> bool:
    return isinstance(val, str) and bool(SHA_RE.fullmatch(val.strip()))


LABEL_RE = re.compile(r"^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")


def valid_evidence_refs(refs) -> bool:
    if not isinstance(refs, list) or len(refs) == 0:
        return False
    for ref in refs:
        if not isinstance(ref, str):
            return False
        s = ref.strip()
        if not s or any(ch.isspace() for ch in s):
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


def non_empty_strings(vals) -> bool:
    return isinstance(vals, list) and len(vals) > 0 and all(is_non_empty_str(v) for v in vals)


def parse_policy_yaml(text: str) -> dict:
    # Minimal strict subset parser matching .gira/config.yaml structure.
    cfg = {
        "repo": "",
        "finish_review_policy": "",
        "branch_policy": {"mode": "", "development_base": "", "production_base": ""},
        "allowed_recorders": [],
        "allowed_base_branches": [],
    }
    section = ""
    list_target = None
    for raw_line in text.replace("\r\n", "\n").split("\n"):
        line = raw_line.split("#", 1)[0].rstrip()
        if not line.strip():
            continue
        indent = len(line) - len(line.lstrip(" "))
        stripped = line.strip()
        if indent == 0:
            section = ""
            list_target = None
            if stripped.startswith("repo:"):
                cfg["repo"] = stripped.split(":", 1)[1].strip().strip("\"'")
            elif stripped.startswith("finish_review_policy:"):
                cfg["finish_review_policy"] = stripped.split(":", 1)[1].strip().strip("\"'")
            elif stripped == "recorded_review:":
                section = "recorded_review"
            elif stripped == "branch_policy:":
                section = "branch_policy"
        elif section == "branch_policy":
            if ":" in stripped:
                k, v = stripped.split(":", 1)
                k = k.strip()
                if k in cfg["branch_policy"]:
                    cfg["branch_policy"][k] = v.strip().strip("\"'")
        elif section == "recorded_review":
            if stripped.startswith("allowed_recorders:"):
                list_target = "allowed_recorders"
                rest = stripped.split(":", 1)[1].strip()
                if rest.startswith("[") and rest.endswith("]"):
                    inner = rest[1:-1].strip()
                    if inner:
                        cfg[list_target].extend([x.strip().strip("\"'") for x in inner.split(",") if x.strip()])
                    list_target = None
            elif stripped.startswith("allowed_base_branches:"):
                list_target = "allowed_base_branches"
                rest = stripped.split(":", 1)[1].strip()
                if rest.startswith("[") and rest.endswith("]"):
                    inner = rest[1:-1].strip()
                    if inner:
                        cfg[list_target].extend([x.strip().strip("\"'") for x in inner.split(",") if x.strip()])
                    list_target = None
            elif stripped.startswith("- ") and list_target:
                cfg[list_target].append(stripped[2:].strip().strip("\"'"))
            elif indent <= 2 and ":" in stripped:
                list_target = None
    return cfg


def validate_go_behavioral_evidence(receipt: dict) -> str | None:
    # Return a failure reason if a GO receipt lacks complete observed acceptance
    # evidence or falsification. Code notes are never accepted as pass evidence.
    code_notes = receipt.get("code_notes")
    if code_notes is not None and not (
        isinstance(code_notes, list) and all(is_non_empty_str(n) for n in code_notes)
    ):
        return "code_notes must be an array of non-empty strings"

    ev = receipt.get("acceptance_evidence")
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
            return f"acceptance_evidence criterion is not met (status={st!r})"
        env = item.get("environment")
        if env not in ("real", "실제", "substitute", "대체"):
            return f"acceptance_evidence item has invalid environment={env!r}"
        if env in ("substitute", "대체") and not is_non_empty_str(item.get("scope_note")):
            return "substitute environment evidence requires non-empty scope_note"

    fals = receipt.get("falsification")
    if not isinstance(fals, dict) or set(fals.keys()) != FALSIFICATION_KEYS:
        return "GO receipt requires falsification object with if_wrong_signal and observed"
    if not is_non_empty_str(fals.get("if_wrong_signal")) or not is_non_empty_str(fals.get("observed")):
        return "falsification requires non-empty if_wrong_signal and observed"
    return None


def decode_receipt(body: str):
    trimmed = (body or "").strip()
    if not trimmed.startswith(MARKER):
        return None, False, None
    raw = trimmed[len(MARKER):].strip()
    decoder = json.JSONDecoder()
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
        return None, True, f"unknown fields: {sorted(extra)}"
    return obj, True, None


def validate_receipt_history(repo: str, pr_num: int, allowed_recorders: set, login: str, receipt: dict) -> None:
    if receipt.get("schema_version") != SCHEMA:
        raise ValueError("unsupported schema_version")
    rec_repo = receipt.get("repository")
    if not isinstance(rec_repo, str) or rec_repo.strip().lower() != repo.lower():
        raise ValueError("repository mismatch")
    if not isinstance(receipt.get("pull_request"), int) or isinstance(receipt.get("pull_request"), bool) or receipt.get("pull_request") != pr_num:
        raise ValueError("pull_request mismatch")
    if not is_full_sha(receipt.get("head_sha")) or not is_full_sha(receipt.get("base_sha")):
        raise ValueError("head_sha or base_sha must be 40-char hex")
    if not isinstance(receipt.get("base_ref"), str) or not receipt["base_ref"].strip():
        raise ValueError("missing base_ref")
    rec_login = receipt.get("recorder")
    if not isinstance(rec_login, str) or rec_login.strip().lower() != login.lower() or login.lower() not in allowed_recorders:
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
    if not is_non_empty_str(r_id_raw) or not is_non_empty_str(i_id_raw):
        raise ValueError("reviewer and implementer IDs must be non-empty strings")
    if not is_non_empty_str(r_ref_raw) or not is_non_empty_str(i_ref_raw):
        raise ValueError("reviewer and implementer run_ref must be non-empty strings")
    r_id = r_id_raw.strip()
    i_id = i_id_raw.strip()
    r_ref = r_ref_raw.strip()
    i_ref = i_ref_raw.strip()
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
        if not is_non_empty_str(fid_raw) or not is_non_empty_str(summary_raw) or sev not in ("blocking", "non_blocking") or st not in ("open", "resolved"):
            raise ValueError("incomplete finding")
        fid = fid_raw.strip()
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


repo, pr_arg, pr_path, cfg_path, policy_file, reviews_path = sys.argv[1:7]
pr_num = int(pr_arg)

pr_data = json.load(open(pr_path, encoding="utf-8"))
live_head = pr_data["head"]["sha"].strip().lower()
live_base_sha = pr_data["base"]["sha"].strip().lower()
live_base_ref = pr_data["base"]["ref"].strip()

cfg_meta = json.load(open(cfg_path, encoding="utf-8"))
if cfg_meta.get("type") != "file" or cfg_meta.get("path") != policy_file or cfg_meta.get("encoding") != "base64":
    fail(1, f"관측 불가: base policy file {policy_file} metadata invalid")
try:
    cfg_text = base64.b64decode("".join((cfg_meta.get("content") or "").split())).decode("utf-8")
except Exception:
    fail(1, f"관측 불가: cannot decode base policy {policy_file}")

if policy_file.endswith(".toml"):
    try:
        import tomllib
        parsed_toml = tomllib.loads(cfg_text)
        rr = parsed_toml.get("recorded_review") or {}
        bp = parsed_toml.get("branch_policy") or {}
        policy = {
            "repo": str(parsed_toml.get("repo") or ""),
            "finish_review_policy": str(parsed_toml.get("finish_review_policy") or ""),
            "branch_policy": {
                "mode": str(bp.get("mode") or ""),
                "development_base": str(bp.get("development_base") or ""),
                "production_base": str(bp.get("production_base") or ""),
            },
            "allowed_recorders": [str(x) for x in (rr.get("allowed_recorders") or [])],
            "allowed_base_branches": [str(x) for x in (rr.get("allowed_base_branches") or [])],
        }
    except Exception:
        fail(1, "관측 불가: invalid TOML base policy")
else:
    policy = parse_policy_yaml(cfg_text)

if policy["repo"] and policy["repo"].strip().lower() != repo.lower():
    fail(1, f"관측 불가: base policy repo binding {policy['repo']} != {repo}")

if policy["finish_review_policy"].strip().lower() != "required_or_recorded_independent":
    fail(1, f"관측 불가: base finish_review_policy={policy['finish_review_policy'] or 'missing'} does not enable recorded independent reviews")

bp = policy["branch_policy"]
dev_base = bp["development_base"].strip()
prod_base = bp["production_base"].strip()
if not dev_base or not prod_base or dev_base == prod_base:
    fail(1, "관측 불가: base policy requires distinct branch_policy.development_base and production_base")

allowed_recorders = {x.strip().lower() for x in policy["allowed_recorders"] if x.strip()}
allowed_bases = {x.strip() for x in policy["allowed_base_branches"] if x.strip()}
if not allowed_recorders:
    fail(1, "관측 불가: base policy has empty allowed_recorders")
if not allowed_bases or prod_base in allowed_bases or any(b != dev_base for b in allowed_bases):
    fail(1, f"관측 불가: allowed_base_branches must contain only development_base={dev_base} (never production_base={prod_base})")
if live_base_ref not in allowed_bases:
    fail(1, f"관측 불가: PR base_ref={live_base_ref} is not in base-committed allowed_base_branches")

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

# Sort and validate relevant reviews (matching sortAndValidateFinishReviews).
ordered = []
seen_review_ids = set()
for r in reviews:
    if not isinstance(r, dict):
        fail(1, "관측 불가: invalid review record")
    state = str(r.get("state") or "").strip().upper()
    body = str(r.get("body") or "")
    relevant = state in ("APPROVED", "CHANGES_REQUESTED", "DISMISSED") or body.strip().startswith(MARKER)
    if not relevant:
        ordered.append((False, None, 0, r))
        continue
    rid = r.get("id")
    if not isinstance(rid, int) or isinstance(rid, bool) or rid <= 0 or rid in seen_review_ids:
        fail(1, "관측 불가: relevant review missing valid unique positive ID")
    seen_review_ids.add(rid)
    sub_raw = r.get("submitted_at")
    if not isinstance(sub_raw, str):
        fail(1, "관측 불가: relevant review missing submitted_at")
    try:
        submitted = parse_rfc3339(sub_raw)
    except Exception:
        fail(1, "관측 불가: relevant review has invalid submitted_at")
    ordered.append((True, submitted, rid, r))

ordered.sort(key=lambda item: (0 if item[0] else 1, item[1] or dt.datetime.min.replace(tzinfo=dt.timezone.utc), item[2]))
sorted_reviews = [item[3] for item in ordered]

# Check active CHANGES_REQUESTED reviews.
latest_native = {}
for r in sorted_reviews:
    state = str(r.get("state") or "").strip().upper()
    if state not in ("APPROVED", "CHANGES_REQUESTED", "DISMISSED"):
        continue
    login = str((r.get("user") or {}).get("login") or "").strip().lower()
    if not login:
        if state == "CHANGES_REQUESTED":
            fail(3, "확인 안 됨: active CHANGES_REQUESTED review present")
        continue
    latest_native[login] = state
if any(st == "CHANGES_REQUESTED" for st in latest_native.values()):
    fail(3, "확인 안 됨: active CHANGES_REQUESTED review blocks merge")

# Evaluate recorded independent review receipts.
unresolved_findings = set()  # (recorder_lower, reviewer_id_lower, finding_id)
unresolved_malformed = {}    # review_id -> recorder_lower
latest_current = None
stale = False

for r in sorted_reviews:
    receipt, marked, dec_err = decode_receipt(r.get("body") or "")
    if not marked:
        continue
    login = str((r.get("user") or {}).get("login") or "").strip()
    login_lower = login.lower()
    if login_lower not in allowed_recorders:
        continue
    rid = r.get("id")
    r_state = str(r.get("state") or "").strip().upper()
    r_commit = str(r.get("commit_id") or "").strip().lower()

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
    if r_commit != receipt["head_sha"].strip().lower():
        unresolved_malformed[rid] = login_lower
        latest_current = ("malformed", "review commit_id does not match receipt head_sha")
        continue

    current = (
        receipt["head_sha"].strip().lower() == live_head
        and receipt["base_sha"].strip().lower() == live_base_sha
        and receipt["base_ref"].strip() == live_base_ref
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

    reviewer_lower = receipt["reviewer"]["id"].strip().lower()
    for f in receipt["findings"]:
        if f["severity"] != "blocking":
            continue
        fkey = (login_lower, reviewer_lower, f["id"].strip())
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
            latest_current = ("blocked", rid, login, receipt["reviewer"]["id"].strip())
        continue
    if current:
        ev_err = validate_go_behavioral_evidence(receipt)
        if ev_err is not None:
            latest_current = ("evidence_blocked", rid, login, receipt["reviewer"]["id"].strip(), ev_err)
        else:
            latest_current = ("go", rid, login, receipt["reviewer"]["id"].strip())

if unresolved_malformed:
    fail(1, f"관측 불가: unresolved malformed receipt(s) {sorted(unresolved_malformed.keys())}")
if unresolved_findings:
    ids = sorted(k[2] for k in unresolved_findings)
    fail(3, f"확인 안 됨: unresolved blocking finding(s): {','.join(ids)}")
if latest_current and latest_current[0] == "go":
    _, rid, login, reviewer_id = latest_current
    fail(0, f"확인됨 review_id={rid} recorder={login} reviewer={reviewer_id} pr={pr_num} head={live_head} base={live_base_sha}")
if latest_current and latest_current[0] == "evidence_blocked":
    _, rid, login, reviewer_id, ev_err = latest_current
    fail(3, f"확인 안 됨 review_id={rid} recorder={login} reviewer={reviewer_id} pr={pr_num} head={live_head} reason={ev_err}")
if latest_current and latest_current[0] == "blocked":
    _, rid, login, reviewer_id = latest_current
    fail(3, f"확인 안 됨 review_id={rid} recorder={login} reviewer={reviewer_id} pr={pr_num} head={live_head}")
if stale:
    fail(1, f"관측 불가: recorded review is stale for live head={live_head} base={live_base_sha}")
fail(1, f"관측 불가: no valid gira:independent-review/v1 receipt for live head={live_head}")
PY
