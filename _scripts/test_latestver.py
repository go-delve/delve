import contextlib
import io
import json
from pathlib import Path
import runpy
import sys
import unittest
from unittest.mock import patch


class LatestVersionTest(unittest.TestCase):
    def select(self, series):
        script = Path(__file__).with_name("latestver.py")
        catalog = ["go1.26.0", "go1.20.1", "go1.2.2", "go1.2", "go1.3rc1"]
        body = json.dumps([{"version": version} for version in catalog]).encode()
        output = io.StringIO()
        with patch.object(sys, "argv", [str(script), series]):
            with patch("urllib.request.urlopen", return_value=io.BytesIO(body)):
                with contextlib.redirect_stdout(output), self.assertRaises(SystemExit) as exit:
                    runpy.run_path(str(script), run_name="__main__")
        return exit.exception.code, output.getvalue()

    def test_matches_the_requested_minor_series(self):
        self.assertEqual(self.select("go1.2"), (0, "go1.2.2\n"))
        self.assertEqual(self.select("go1.3"), (0, "go1.3rc1\n"))

    def test_reports_missing_release(self):
        status, output = self.select("go1.4")
        self.assertIn("No Go release matches", status)
        self.assertEqual(output, "")


if __name__ == "__main__":
    unittest.main()
