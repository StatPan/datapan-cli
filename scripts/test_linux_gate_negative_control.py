"""Temporary negative control for the hosted Linux PR gate; remove before review."""

import unittest


class LinuxGateNegativeControl(unittest.TestCase):
    def test_propagates_failure(self):
        self.fail("CLI_260_INTENTIONAL_FAILURE: Linux PR checks must block this revision")
