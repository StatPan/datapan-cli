import importlib.util
import pathlib
import unittest

SCRIPT_PATH = pathlib.Path(__file__).with_name("ci-scope.py")
SPEC = importlib.util.spec_from_file_location("ci_scope", SCRIPT_PATH)
assert SPEC is not None and SPEC.loader is not None
ci_scope = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(ci_scope)


class TestCIScope(unittest.TestCase):
    def test_non_pr_events_run_full(self) -> None:
        for event in ("push", "schedule", "workflow_dispatch"):
            with self.subTest(event=event):
                res = ci_scope.classify(event, set(), ["docs/guide.md"])
                self.assertTrue(res["run_full"])
                self.assertEqual(res["go_packages"], "./...")
                self.assertEqual(
                    res["os_matrix"],
                    '["ubuntu-latest","macos-latest","windows-latest"]',
                )

    def test_ci_full_label_forces_full(self) -> None:
        res = ci_scope.classify("pull_request", {"ci:full"}, ["docs/guide.md"])
        self.assertTrue(res["run_full"])
        self.assertTrue(res["run_go"])
        self.assertTrue(res["run_journey"])
        self.assertFalse(res["docs_only"])
        self.assertEqual(res["os_matrix"], '["ubuntu-latest"]')

    def test_pr_full_suite_change_uses_linux_matrix(self) -> None:
        for path in ("go.mod", "schemas/example.json"):
            with self.subTest(path=path):
                res = ci_scope.classify("pull_request", set(), [path])
                self.assertTrue(res["run_full"])
                self.assertEqual(res["os_matrix"], '["ubuntu-latest"]')

    def test_pure_docs_skips_heavy_checks(self) -> None:
        res = ci_scope.classify("pull_request", set(), ["docs/guide.md"])
        self.assertFalse(res["run_full"])
        self.assertTrue(res["docs_only"])
        self.assertFalse(res["run_go"])
        self.assertFalse(res["run_build"])
        self.assertFalse(res["run_scripts"])
        self.assertFalse(res["run_journey"])
        self.assertEqual(res["os_matrix"], '["ubuntu-latest"]')

    def test_readme_runs_governance_only(self) -> None:
        res = ci_scope.classify("pull_request", set(), ["README.md"])
        self.assertTrue(res["run_governance"])
        self.assertTrue(res["docs_only"])
        self.assertFalse(res["run_go"])
        self.assertFalse(res["run_journey"])
        self.assertEqual(res["os_matrix"], '["ubuntu-latest"]')

    def test_internal_datago_fans_out_to_cli(self) -> None:
        res = ci_scope.classify("pull_request", set(), ["internal/datago/client.go"])
        self.assertFalse(res["run_full"])
        self.assertTrue(res["run_go"])
        self.assertEqual(res["go_packages"], "./internal/cli/... ./internal/datago/...")
        self.assertTrue(res["run_build"])
        self.assertTrue(res["run_journey"])
        self.assertEqual(res["os_matrix"], '["ubuntu-latest"]')

    def test_pr_build_scope_uses_linux_matrix(self) -> None:
        res = ci_scope.classify("pull_request", set(), ["cmd/datapan/main.go"])
        self.assertFalse(res["run_full"])
        self.assertTrue(res["run_build"])
        self.assertTrue(res["run_journey"])
        self.assertEqual(res["os_matrix"], '["ubuntu-latest"]')

    def test_verify_consumer_receipt_runs_linux_only_without_build_or_journey(self) -> None:
        res = ci_scope.classify(
            "pull_request", set(), ["cmd/verify-consumer-receipt/main.go"]
        )
        self.assertFalse(res["run_full"])
        self.assertTrue(res["run_go"])
        self.assertEqual(
            res["go_packages"],
            "./cmd/verify-consumer-receipt/... ./internal/cli/...",
        )
        self.assertFalse(res["run_build"])
        self.assertFalse(res["run_journey"])
        self.assertEqual(res["os_matrix"], '["ubuntu-latest"]')

    def test_check_first_run_ux_triggers_go_build_and_scripts(self) -> None:
        res = ci_scope.classify(
            "pull_request", set(), ["scripts/check-first-run-ux/main.go"]
        )
        self.assertFalse(res["run_full"])
        self.assertTrue(res["run_go"])
        self.assertTrue(res["run_build"])
        self.assertTrue(res["run_scripts"])
        self.assertEqual(res["go_packages"], "./scripts/check-first-run-ux/...")
        self.assertEqual(res["os_matrix"], '["ubuntu-latest"]')

    def test_install_script_runs_scripts_only_linux_on_pr(self) -> None:
        res = ci_scope.classify("pull_request", set(), ["scripts/install.sh"])
        self.assertFalse(res["run_full"])
        self.assertTrue(res["run_scripts"])
        self.assertFalse(res["run_go"])
        self.assertFalse(res["run_journey"])
        self.assertEqual(res["os_matrix"], '["ubuntu-latest"]')

    def test_unknown_file_fails_closed_to_full(self) -> None:
        res = ci_scope.classify("pull_request", set(), ["Makefile"])
        self.assertTrue(res["run_full"])
        self.assertEqual(res["go_packages"], "./...")
        self.assertEqual(res["os_matrix"], '["ubuntu-latest"]')

    def test_empty_file_list_fails_closed_to_full(self) -> None:
        res = ci_scope.classify("pull_request", set(), [])
        self.assertTrue(res["run_full"])
        self.assertEqual(res["os_matrix"], '["ubuntu-latest"]')


if __name__ == "__main__":
    unittest.main()
