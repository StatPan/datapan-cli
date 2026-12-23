#!/usr/bin/env python3
"""Classify changed files into minimal CI scopes (fail-closed)."""

from __future__ import annotations

import argparse
import json
import subprocess
import sys
from pathlib import Path

FULL_OS_MATRIX = ["ubuntu-latest", "macos-latest", "windows-latest"]
LINUX_ONLY_MATRIX = ["ubuntu-latest"]

GOVERNANCE_FILES = {
    "LICENSE",
    "NOTICE",
    "CONTRIBUTING.md",
    "SECURITY.md",
    "TRADEMARKS.md",
    "docs/source-rights.md",
    "README.md",
    "scripts/check-governance.sh",
}

FULL_SUITE_FILES = {
    "go.mod",
    "go.sum",
    ".github/workflows/ci.yml",
}

FULL_SUITE_PREFIXES = (
    "schemas/",
)

PURE_DOCS_FILES = {
    ".gitignore",
    ".github/release-notes.md",
}

PURE_DOCS_PREFIXES = (
    "docs/",
    ".github/ISSUE_TEMPLATE/",
)


def _norm(path: str) -> str:
    return path.strip().replace("\\", "/").lstrip("./")


def _parse_labels(raw: str) -> set[str]:
    if not raw:
        return set()
    return {item.strip().lower() for item in raw.split(",") if item.strip()}


def _git_changed_files(base: str, head: str) -> list[str] | None:
    if not base or not head:
        return None
    try:
        proc = subprocess.run(
            ["git", "diff", "--name-only", f"{base}...{head}"],
            check=True,
            capture_output=True,
            text=True,
        )
    except (OSError, subprocess.CalledProcessError):
        return None
    return [_norm(line) for line in proc.stdout.splitlines() if line.strip()]


def classify(event: str, labels: set[str], files: list[str] | None) -> dict[str, object]:
    run_full = False
    run_go = False
    run_scripts = False
    run_governance = False
    run_build = False
    run_journey = False
    packages: set[str] = set()

    if event != "pull_request":
        run_full = True
    elif "ci:full" in labels:
        run_full = True
    elif not files:
        run_full = True
    else:
        for raw_path in files:
            path = _norm(raw_path)
            if not path:
                continue

            if path in FULL_SUITE_FILES or path.startswith(FULL_SUITE_PREFIXES):
                run_full = True
                break

            matched = False

            if path in GOVERNANCE_FILES:
                run_governance = True
                matched = True
                if path == "scripts/check-governance.sh":
                    run_scripts = True
                continue

            if path in PURE_DOCS_FILES or path.startswith(PURE_DOCS_PREFIXES) or (
                path.endswith(".md") and "/" not in path
            ):
                matched = True
                continue

            if path.startswith("internal/datago/"):
                run_go = True
                run_build = True
                run_journey = True
                packages.update(["./internal/datago/...", "./internal/cli/..."])
                matched = True
            elif path.startswith("internal/provider/"):
                run_go = True
                run_build = True
                run_journey = True
                packages.update(["./internal/provider/...", "./internal/cli/..."])
                matched = True
            elif path.startswith("internal/cli/"):
                run_go = True
                run_build = True
                run_journey = True
                packages.add("./internal/cli/...")
                matched = True
            elif path.startswith("cmd/datapan/") or path.startswith("cmd/dp/"):
                run_go = True
                run_build = True
                run_journey = True
                packages.update(["./cmd/datapan/...", "./cmd/dp/..."])
                matched = True
            elif path.startswith("cmd/verify-consumer-receipt/"):
                run_go = True
                packages.update(["./cmd/verify-consumer-receipt/...", "./internal/cli/..."])
                matched = True
            elif path.startswith("scripts/check-release-build/"):
                run_go = True
                run_build = True
                run_scripts = True
                packages.add("./scripts/check-release-build/...")
                matched = True
            elif path.startswith("scripts/check-first-run-ux/"):
                run_go = True
                run_build = True
                run_scripts = True
                packages.add("./scripts/check-first-run-ux/...")
                matched = True
            elif path == "scripts/smoke-registry-journey.ps1":
                run_scripts = True
                run_journey = True
                matched = True
            elif path.startswith("scripts/"):
                run_scripts = True
                matched = True
            elif path == ".github/workflows/registry-journey.yml":
                run_journey = True
                matched = True
            elif path.startswith(".github/workflows/") and (
                path.endswith(".yml") or path.endswith(".yaml")
            ):
                run_scripts = True
                matched = True

            if not matched:
                run_full = True
                break

    if run_full:
        run_go = True
        run_scripts = True
        run_governance = True
        run_build = True
        run_journey = True
        go_packages = "./..."
        docs_only = False
    else:
        docs_only = not (run_go or run_scripts or run_build or run_journey)
        go_packages = " ".join(sorted(packages))

    os_matrix = LINUX_ONLY_MATRIX if event == "pull_request" else FULL_OS_MATRIX

    return {
        "run_full": run_full,
        "run_go": run_go,
        "go_packages": go_packages,
        "run_scripts": run_scripts,
        "run_governance": run_governance,
        "run_build": run_build,
        "run_journey": run_journey,
        "docs_only": docs_only,
        "os_matrix": json.dumps(os_matrix, separators=(",", ":")),
    }


def _write_github_output(output_path: str, result: dict[str, object]) -> None:
    lines: list[str] = []
    for key, value in result.items():
        if isinstance(value, bool):
            encoded = "true" if value else "false"
        else:
            encoded = str(value)
        lines.append(f"{key}={encoded}")
    with Path(output_path).open("a", encoding="utf-8") as handle:
        handle.write("\n".join(lines) + "\n")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Classify CI scope from changed files.")
    parser.add_argument("--event", required=True)
    parser.add_argument("--labels", default="")
    parser.add_argument("--base", default="")
    parser.add_argument("--head", default="")
    parser.add_argument("--files-stdin", action="store_true")
    parser.add_argument("--github-output", default="")
    args = parser.parse_args(argv)

    labels = _parse_labels(args.labels)
    if args.files_stdin:
        files: list[str] | None = [
            _norm(line) for line in sys.stdin.read().splitlines() if line.strip()
        ]
    elif args.event == "pull_request":
        files = _git_changed_files(args.base, args.head)
    else:
        files = None

    result = classify(args.event, labels, files)
    if args.github_output:
        _write_github_output(args.github_output, result)
    print(json.dumps(result, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
