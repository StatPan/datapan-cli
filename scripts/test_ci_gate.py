import contextlib
import importlib.util
import io
import pathlib
import unittest
from unittest import mock

SCRIPT_PATH = pathlib.Path(__file__).with_name("ci-gate.py")
SPEC = importlib.util.spec_from_file_location("ci_gate", SCRIPT_PATH)
assert SPEC is not None and SPEC.loader is not None
ci_gate = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(ci_gate)

REPOSITORY = "StatPan/datapan-cli"
RUN_ID = 51367630191
HEAD_SHA = "f82d064893e27c54ef6aaf7e715b0ff70b2f3aa7"
CHECK_ID = 158704032429
OTHER_CHECK_ID = 158704032500
ANNOTATION_MESSAGE = (
    "The job was not acquired by Runner of type hosted even after multiple attempts"
)


def _job(**overrides):
    job = {
        "id": CHECK_ID,
        "run_id": RUN_ID,
        "run_attempt": 1,
        "head_sha": HEAD_SHA,
        "status": "completed",
        "conclusion": "cancelled",
        "name": "Go test (macos-latest)",
        "steps": [],
        "check_run_url": (
            f"https://api.github.com/repos/{REPOSITORY}/check-runs/{CHECK_ID}"
        ),
        "runner_id": 0,
        "runner_name": "",
    }
    job.update(overrides)
    return job


def _annotations(message=ANNOTATION_MESSAGE, level="failure"):
    return [
        {
            "path": ".github",
            "annotation_level": level,
            "title": "",
            "message": message,
            "raw_details": "",
        },
        {
            "path": ".github",
            "annotation_level": "notice",
            "title": "",
            "message": "capacity notice",
            "raw_details": "",
        },
    ]


class TestCIGate(unittest.TestCase):
    def _run(
        self,
        *,
        jobs,
        annotations,
        results=None,
        attempt=1,
        token="test-token",
        jobs_payload=None,
    ):
        if results is None:
            results = {"changes": "success", "test": "cancelled"}
        calls = []

        def fetch(url, used_token):
            calls.append((url, used_token))
            if "/actions/runs/" in url:
                if jobs_payload is not None:
                    if isinstance(jobs_payload, Exception):
                        raise jobs_payload
                    return jobs_payload
                return {"total_count": len(jobs), "jobs": jobs}
            if "/check-runs/" in url:
                check_id = int(url.split("/check-runs/", 1)[1].split("/", 1)[0])
                value = annotations.get(check_id, [])
                if isinstance(value, Exception):
                    raise value
                return value
            raise AssertionError(f"unexpected URL: {url}")

        code, message = ci_gate.adjudicate_cancelled(
            results,
            repository=REPOSITORY,
            run_id=RUN_ID,
            run_attempt=attempt,
            head_sha=HEAD_SHA,
            token=token,
            fetch_json=fetch,
            required_success={"changes"},
        )
        return code, message, calls

    def _assert_no_guidance(self, message):
        lower = message.lower()
        for forbidden in ("recheck", "re-run", "rerun", "report to pm"):
            self.assertNotIn(forbidden, lower)

    def test_results_success_and_skipped_pass_without_api(self):
        with mock.patch.object(
            ci_gate, "_http_json", side_effect=AssertionError("API must not be called")
        ):
            with contextlib.redirect_stdout(io.StringIO()) as output:
                code = ci_gate.main(
                    [
                        "results",
                        "--require-success",
                        "changes",
                        "--result",
                        "changes=success",
                        "--result",
                        "test=skipped",
                    ]
                )
        self.assertEqual(code, ci_gate.EXIT_PASS)
        self.assertIn("gate passed", output.getvalue())

    def test_results_failure_blocks_without_recheck_guidance(self):
        for results in (
            {"changes": "success", "test": "failure"},
            {"changes": "success", "test": "failure", "governance": "cancelled"},
        ):
            with self.subTest(results=results):
                code, message = ci_gate.check_results(results, {"changes"})
                self.assertEqual(code, ci_gate.EXIT_BLOCKED)
                self._assert_no_guidance(message)

    def test_cancelled_results_never_pass_without_proof(self):
        code, message = ci_gate.check_results(
            {"changes": "success", "latest-registry": "cancelled"}, {"changes"}
        )
        self.assertEqual(code, ci_gate.EXIT_BLOCKED)
        self.assertIn("indeterminate", message)
        self._assert_no_guidance(message)

    def test_required_changes_skipped_or_missing_blocks(self):
        for results in (
            {"changes": "skipped", "test": "success"},
            {"test": "success"},
        ):
            with self.subTest(results=results):
                code, message = ci_gate.check_results(results, {"changes"})
                self.assertEqual(code, ci_gate.EXIT_BLOCKED)
                self._assert_no_guidance(message)

    def test_exact_attempt_one_proves_infrastructure_and_gives_one_recheck(self):
        gate_job = _job(
            id=158715300661,
            name="CI Gate",
            status="in_progress",
            conclusion=None,
            runner_id=None,
            runner_name=None,
            steps=None,
            check_run_url=None,
        )
        code, message, calls = self._run(
            jobs=[gate_job, _job()], annotations={CHECK_ID: _annotations()}
        )
        self.assertEqual(code, ci_gate.EXIT_INFRASTRUCTURE)
        self.assertNotEqual(code, 0)
        self.assertIn("recheck", message.lower())
        self.assertIn("attempt 1", message.lower())
        self.assertIn("PM", message)
        self.assertEqual(len(calls), 2)
        self.assertIn(f"/runs/{RUN_ID}/attempts/1/jobs", calls[0][0])
        self.assertIn(f"/check-runs/{CHECK_ID}/annotations", calls[1][0])
        self.assertEqual({token for _, token in calls}, {"test-token"})

    def test_recurring_attempt_two_reports_pm_without_recheck(self):
        code, message, calls = self._run(
            jobs=[_job(run_attempt=2)],
            annotations={CHECK_ID: _annotations()},
            attempt=2,
        )
        self.assertEqual(code, ci_gate.EXIT_INFRASTRUCTURE)
        self.assertIn("attempt 2", message)
        self.assertIn("PM", message)
        self.assertNotIn("recheck", message.lower())
        self.assertNotIn("re-run", message.lower())
        self.assertEqual(len(calls), 2)

    def test_non_matching_job_states_are_blocked_without_guidance(self):
        cases = (
            ("runner_id", [_job(runner_id=1)]),
            ("runner_name", [_job(runner_name="GitHub Actions 1000029560")]),
            ("steps", [_job(steps=[{"name": "Set up job"}])]),
            ("run_id_mismatch", [_job(run_id=RUN_ID + 1)]),
            ("run_attempt_mismatch", [_job(run_attempt=2)]),
            ("head_sha_mismatch", [_job(head_sha="0" * 40)]),
            (
                "foreign_check_run",
                [
                    _job(
                        check_run_url=(
                            "https://api.github.com/repos/other/repo/check-runs/1"
                        )
                    )
                ],
            ),
            ("failure_conclusion", [_job(conclusion="failure")]),
            ("unknown_conclusion", [_job(conclusion="timed_out")]),
        )
        for name, jobs in cases:
            with self.subTest(name=name):
                code, message, _ = self._run(
                    jobs=jobs, annotations={CHECK_ID: _annotations()}
                )
                self.assertEqual(code, ci_gate.EXIT_BLOCKED)
                self._assert_no_guidance(message)

    def test_inexact_annotations_or_manual_cancellation_block(self):
        cases = (
            ("suffix", _annotations(message=ANNOTATION_MESSAGE + ".")),
            ("lowercase", _annotations(message=ANNOTATION_MESSAGE.lower())),
            ("wrong_level", _annotations(level="warning")),
            (
                "notice_only",
                [{"annotation_level": "notice", "message": ANNOTATION_MESSAGE}],
            ),
            ("mixed_failure", _annotations() + _annotations(message="test failed")),
            ("possibly_truncated", _annotations() * 50),
            ("empty", []),
            ("not_list", {"annotations": []}),
            ("lookup_error", ci_gate.LookupFailure("annotations unavailable")),
        )
        for name, annotations in cases:
            with self.subTest(name=name):
                code, message, _ = self._run(
                    jobs=[_job()], annotations={CHECK_ID: annotations}
                )
                self.assertEqual(code, ci_gate.EXIT_BLOCKED)
                self._assert_no_guidance(message)

    def test_failure_or_mixed_cancellation_blocks_without_recheck(self):
        failure_job = _job(
            id=OTHER_CHECK_ID,
            name="Go test (ubuntu-latest)",
            conclusion="failure",
            runner_id=1,
            runner_name="GitHub Actions 100",
            check_run_url=(
                f"https://api.github.com/repos/{REPOSITORY}/check-runs/{OTHER_CHECK_ID}"
            ),
        )
        code, message, calls = self._run(
            jobs=[_job(), failure_job], annotations={CHECK_ID: _annotations()}
        )
        self.assertEqual(code, ci_gate.EXIT_BLOCKED)
        self._assert_no_guidance(message)
        self.assertEqual(len(calls), 1)

        second_cancelled = _job(
            id=OTHER_CHECK_ID,
            name="Go test (windows-latest)",
            check_run_url=(
                f"https://api.github.com/repos/{REPOSITORY}/check-runs/{OTHER_CHECK_ID}"
            ),
        )
        code, message, _ = self._run(
            jobs=[_job(), second_cancelled],
            annotations={CHECK_ID: _annotations(), OTHER_CHECK_ID: []},
        )
        self.assertEqual(code, ci_gate.EXIT_BLOCKED)
        self._assert_no_guidance(message)

        code, message, calls = self._run(
            jobs=[_job()],
            annotations={CHECK_ID: _annotations()},
            results={
                "changes": "success",
                "test": "cancelled",
                "governance": "failure",
            },
        )
        self.assertEqual(code, ci_gate.EXIT_BLOCKED)
        self._assert_no_guidance(message)
        self.assertEqual(calls, [])

    def test_lookup_and_context_failures_fail_closed_without_guidance(self):
        cases = (
            (
                "jobs_lookup",
                dict(
                    jobs=[],
                    annotations={},
                    jobs_payload=ci_gate.LookupFailure("jobs unavailable"),
                ),
            ),
            (
                "jobs_runtime_error",
                dict(jobs=[], annotations={}, jobs_payload=RuntimeError("boom")),
            ),
            (
                "incomplete_jobs",
                dict(
                    jobs=[_job()],
                    annotations={CHECK_ID: _annotations()},
                    jobs_payload={"total_count": 2, "jobs": [_job()]},
                ),
            ),
            (
                "no_cancelled_job",
                dict(
                    jobs=[
                        _job(
                            conclusion="success",
                            runner_id=1,
                            runner_name="runner",
                            steps=[{"name": "Run tests"}],
                        )
                    ],
                    annotations={},
                ),
            ),
            (
                "missing_token",
                dict(
                    jobs=[_job()],
                    annotations={CHECK_ID: _annotations()},
                    token="",
                ),
            ),
        )
        for name, kwargs in cases:
            with self.subTest(name=name):
                code, message, _ = self._run(**kwargs)
                self.assertEqual(code, ci_gate.EXIT_BLOCKED)
                self._assert_no_guidance(message)


if __name__ == "__main__":
    unittest.main()
