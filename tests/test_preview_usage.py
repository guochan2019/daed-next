"""Usage examples served by the Python preview."""
import json
import tempfile
import unittest
from datetime import datetime
from pathlib import Path

from test_suite import InMemoryHandlerInvoker, srv


class PreviewUsageTests(unittest.TestCase):
    def test_consistent_local_hours_and_outbounds(self):
        now = datetime.fromisoformat("2026-01-01T05:37:15+08:00")
        result = srv.preview_usage(now)
        day = result["day"]
        self.assertEqual(day["date"], "2026-01-01")
        self.assertEqual(day["minutes"], 337)
        self.assertEqual(datetime.fromisoformat(day["updatedAt"]), now)
        self.assertEqual(len(day["hours"]), 24)
        for hour, row in enumerate(day["hours"]):
            self.assertEqual(row["known"], hour <= 5)
            self.assertEqual(row["upload"] + row["download"] > 0, hour <= 5)
        for field in ("upload", "download"):
            self.assertEqual(day[field], sum(row[field] for row in day["hours"]))
        self.assertGreater(day["yesterdayAtTime"], 0)
        core = result["core"]
        self.assertLess(datetime.fromisoformat(core["since"]), now)
        self.assertEqual({r["name"]: r["failures"] for r in core["outbounds"]},
                         {"direct": 0, "proxy": 37, "gaming": 4, "streaming": 0})

    def test_preview_route_requires_existing_auth(self):
        with tempfile.TemporaryDirectory() as directory:
            ctx = srv.AppContext(directory, str(Path(directory) / "config.dae"))
            invoker = InMemoryHandlerInvoker(ctx)
            code, body = invoker.call("GET", "/api/v1/usage")
            self.assertEqual(code, 200)
            result = json.loads(body)
            self.assertTrue(result["mock"])
            self.assertEqual(result["mode"], "preview")
            ctx.state["auth"]["enabled"] = True
            code, body = invoker.call("GET", "/api/v1/usage")
            self.assertEqual(code, 401)
            self.assertNotIn("core", json.loads(body))
