#!/usr/bin/env python3
"""Fail-closed PR gate verdicts with exact hosted-runner proof."""

from __future__ import annotations

import argparse
import json
import os
import re
import urllib.request
from typing import Callable, Collection, Mapping

INFRA_ANNOTATION = (
    "The job was not acquired by Runner of type hosted even after multiple attempts"
)
DEFAULT_API_BASE = "https://api.github.com"
REPOSITORY_PATTERN = re.compile(r"^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$")

EXIT_PASS = 0
EXIT_BLOCKED = 1
EXIT_INFRASTRUCTURE = 2

JsonFetcher = Callable[[str, str], object]


class LookupFailure(Exception):
    """Raised when GitHub evidence cannot be fetched or trusted."""


def _parse_results(raw_results: list[str]) -> dict[str, str]:
    results: dict[str, str] = {}
    for raw in raw_results:
        if "=" not in raw:
            raise ValueError("result must be NAME=VALUE")
        name, value = raw.split("=", 1)
        if not name.strip() or name.strip() in results:
            raise ValueError("result names must be non-empty and unique")
        results[name.strip()] = value
    return results


def _precheck_results(
    results: Mapping[str, str], required_success: Collection[str] = ()
) -> str | None:
    if not results:
        return "blocked: no dependent job results were provided"
    missing = sorted(name for name in required_success if name not in results)
    if missing:
        return f"blocked: missing required job result: {', '.join(missing)}"
    failures = sorted(name for name, value in results.items() if value == "failure")
    if failures:
        return f"blocked: failure present in dependent results: {', '.join(failures)}"
    skipped_required = sorted(
        name for name in required_success if results.get(name) == "skipped"
    )
    if skipped_required:
        return (
            "blocked: required job result was skipped: "
            + ", ".join(skipped_required)
        )
    unsupported = sorted(
        (name, value)
        for name, value in results.items()
        if value not in {"success", "skipped", "cancelled"}
    )
    if unsupported:
        detail = ", ".join(f"{name}={value}" for name, value in unsupported)
        return f"blocked: unsupported dependent result: {detail}"
    return None


def check_results(
    results: Mapping[str, str], required_success: Collection[str] = ()
) -> tuple[int, str]:
    problem = _precheck_results(results, required_success)
    if problem is not None:
        return EXIT_BLOCKED, problem
    cancelled = sorted(name for name, value in results.items() if value == "cancelled")
    if cancelled:
        return (
            EXIT_BLOCKED,
            "indeterminate: cancelled dependent result requires hosted-runner proof: "
            + ", ".join(cancelled),
        )
    return EXIT_PASS, "gate passed: dependent results are success or skipped"


def _validate_context(
    repository: str, run_id: int, run_attempt: int, head_sha: str
) -> None:
    if not isinstance(repository, str) or not REPOSITORY_PATTERN.fullmatch(repository):
        raise LookupFailure("invalid repository")
    for name, value in (("run id", run_id), ("run attempt", run_attempt)):
        if type(value) is not int or value <= 0:
            raise LookupFailure(f"invalid {name}")
    if not isinstance(head_sha, str) or not head_sha or head_sha != head_sha.strip():
        raise LookupFailure("invalid head sha")


def _jobs_url(api_base: str, repository: str, run_id: int, run_attempt: int) -> str:
    return (
        f"{api_base}/repos/{repository}/actions/runs/{run_id}"
        f"/attempts/{run_attempt}/jobs?per_page=100"
    )


def _annotations_url(api_base: str, repository: str, check_run_id: int) -> str:
    return (
        f"{api_base}/repos/{repository}/check-runs/"
        f"{check_run_id}/annotations?per_page=100"
    )


def _check_run_id(job: Mapping[str, object], repository: str, api_base: str) -> int:
    url = job.get("check_run_url")
    prefix = f"{api_base}/repos/{repository}/check-runs/"
    if not isinstance(url, str) or not url.startswith(prefix):
        raise LookupFailure("job check_run_url does not match repository")
    suffix = url[len(prefix) :]
    if not suffix.isdigit():
        raise LookupFailure("job check_run_url has no numeric check-run id")
    return int(suffix)


def _load_jobs(
    fetch_json: JsonFetcher,
    token: str,
    api_base: str,
    repository: str,
    run_id: int,
    run_attempt: int,
    head_sha: str,
) -> list[dict[str, object]]:
    data = fetch_json(_jobs_url(api_base, repository, run_id, run_attempt), token)
    if not isinstance(data, dict):
        raise LookupFailure("jobs response is not an object")
    total_count = data.get("total_count")
    jobs = data.get("jobs")
    if type(total_count) is not int or total_count <= 0:
        raise LookupFailure("jobs response has invalid total_count")
    if not isinstance(jobs, list) or len(jobs) != total_count:
        raise LookupFailure("jobs response is incomplete")
    for job in jobs:
        if not isinstance(job, dict):
            raise LookupFailure("jobs response contains a non-object job")
        if job.get("run_id") != run_id or type(job.get("run_id")) is not int:
            raise LookupFailure("job run_id mismatch")
        if (
            job.get("run_attempt") != run_attempt
            or type(job.get("run_attempt")) is not int
        ):
            raise LookupFailure("job run_attempt mismatch")
        job_head = job.get("head_sha")
        if not isinstance(job_head, str) or job_head.lower() != head_sha.lower():
            raise LookupFailure("job head_sha mismatch")
    return jobs


def _has_hosted_acquisition_state(job: Mapping[str, object]) -> bool:
    runner_id = job.get("runner_id")
    return (
        type(runner_id) is int
        and runner_id == 0
        and isinstance(job.get("runner_name"), str)
        and job.get("runner_name") == ""
        and isinstance(job.get("steps"), list)
        and job.get("steps") == []
        and job.get("status") == "completed"
        and job.get("conclusion") == "cancelled"
    )


def _has_exact_failure_annotation(annotations: object) -> bool:
    # A full page may omit contradictory evidence. Never infer from partial data.
    if not isinstance(annotations, list) or len(annotations) >= 100:
        return False
    found = False
    for annotation in annotations:
        if not isinstance(annotation, dict):
            return False
        if annotation.get("annotation_level") == "notice":
            continue
        if (annotation.get("annotation_level") != "failure"
                or annotation.get("message") != INFRA_ANNOTATION):
            return False
        found = True
    return found


def adjudicate_cancelled(
    results: Mapping[str, str],
    *,
    repository: str,
    run_id: int,
    run_attempt: int,
    head_sha: str,
    token: str,
    fetch_json: JsonFetcher | None = None,
    api_base: str = DEFAULT_API_BASE,
    required_success: Collection[str] = (),
) -> tuple[int, str]:
    problem = _precheck_results(results, required_success)
    if problem is not None:
        return EXIT_BLOCKED, problem
    cancelled_results = sorted(
        name for name, value in results.items() if value == "cancelled"
    )
    if not cancelled_results:
        return EXIT_BLOCKED, "blocked: no cancelled dependent result to adjudicate"
    if not isinstance(token, str) or not token.strip():
        return EXIT_BLOCKED, "blocked: GitHub lookup error: missing read-only token"
    try:
        _validate_context(repository, run_id, run_attempt, head_sha)
    except LookupFailure as exc:
        return EXIT_BLOCKED, f"blocked: invalid workflow context: {exc}"

    fetcher = fetch_json or _http_json
    try:
        jobs = _load_jobs(
            fetcher, token, api_base, repository, run_id, run_attempt, head_sha
        )
    except Exception as exc:
        return EXIT_BLOCKED, f"blocked: GitHub jobs lookup error: {exc}"

    cancelled_jobs: list[dict[str, object]] = []
    for job in jobs:
        status = job.get("status")
        conclusion = job.get("conclusion")
        if status != "completed":
            if conclusion is not None:
                return EXIT_BLOCKED, "blocked: job has an inconsistent completion state"
            continue
        if conclusion == "failure":
            return (
                EXIT_BLOCKED,
                f"blocked: failure present in same run: {job.get('name', 'unknown')}",
            )
        if conclusion in {"success", "skipped"}:
            continue
        if conclusion == "cancelled":
            cancelled_jobs.append(job)
            continue
        return (
            EXIT_BLOCKED,
            f"blocked: unsupported job conclusion: {job.get('name', 'unknown')}={conclusion}",
        )

    if not cancelled_jobs:
        return (
            EXIT_BLOCKED,
            "blocked: cancelled dependent result has no cancelled job in the same run attempt",
        )

    proven_names: list[str] = []
    for job in cancelled_jobs:
        name = str(job.get("name", "unknown"))
        if not _has_hosted_acquisition_state(job):
            return (
                EXIT_BLOCKED,
                f"blocked: cancelled job lacks hosted-runner acquisition state: {name}",
            )
        try:
            check_run_id = _check_run_id(job, repository, api_base)
            annotations = fetcher(
                _annotations_url(api_base, repository, check_run_id), token
            )
        except Exception as exc:
            return (
                EXIT_BLOCKED,
                f"blocked: GitHub annotation lookup error for {name}: {exc}",
            )
        if not _has_exact_failure_annotation(annotations):
            return (
                EXIT_BLOCKED,
                f"blocked: cancelled job lacks the exact hosted-runner failure annotation: {name}",
            )
        proven_names.append(name)

    names = ", ".join(proven_names)
    if run_attempt == 1:
        return (
            EXIT_INFRASTRUCTURE,
            f"infrastructure: hosted runner acquisition failure proven for {names} "
            "on attempt 1; operator: perform one full workflow recheck once, and if "
            "it recurs on the next attempt, report to PM",
        )
    return (
        EXIT_INFRASTRUCTURE,
        f"infrastructure: hosted runner acquisition failure recurred on attempt "
        f"{run_attempt} for {names}; report to PM",
    )


def _http_json(url: str, token: str) -> object:
    request = urllib.request.Request(
        url,
        headers={
            "Accept": "application/vnd.github+json",
            "Authorization": f"Bearer {token}",
            "X-GitHub-Api-Version": "2022-11-28",
            "User-Agent": "datapan-cli-ci-gate",
        },
        method="GET",
    )
    try:
        with urllib.request.urlopen(request, timeout=30) as response:
            if response.status != 200:
                raise LookupFailure(f"HTTP {response.status}")
            body = response.read()
    except Exception as exc:
        raise LookupFailure(f"request failed: {exc}") from exc
    try:
        return json.loads(body.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise LookupFailure("response was not valid JSON") from exc


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Fail-closed CI gate verdicts.")
    subparsers = parser.add_subparsers(dest="command", required=True)

    for name in ("results", "cancelled"):
        subparser = subparsers.add_parser(name)
        subparser.add_argument(
            "--result", action="append", default=[], metavar="NAME=VALUE"
        )
        subparser.add_argument(
            "--require-success", action="append", default=[], metavar="NAME"
        )
    cancelled_parser = subparsers.choices["cancelled"]
    cancelled_parser.add_argument("--repository", required=True)
    cancelled_parser.add_argument("--run-id", type=int, required=True)
    cancelled_parser.add_argument("--run-attempt", type=int, required=True)
    cancelled_parser.add_argument("--head-sha", required=True)
    args = parser.parse_args(argv)

    try:
        results = _parse_results(args.result)
    except ValueError as exc:
        print(f"blocked: {exc}")
        return EXIT_BLOCKED

    if args.command == "results":
        code, message = check_results(results, args.require_success)
    else:
        code, message = adjudicate_cancelled(
            results,
            repository=args.repository,
            run_id=args.run_id,
            run_attempt=args.run_attempt,
            head_sha=args.head_sha,
            token=os.environ.get("GITHUB_TOKEN", ""),
            api_base=(os.environ.get("GITHUB_API_URL") or DEFAULT_API_BASE).rstrip("/"),
            required_success=args.require_success,
        )
    if args.command == "cancelled":
        print("indeterminate: cancelled dependency; not a pass")
    print(message)
    return code


if __name__ == "__main__":
    raise SystemExit(main())
