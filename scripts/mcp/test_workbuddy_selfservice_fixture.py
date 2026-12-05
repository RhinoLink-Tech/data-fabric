"""Keep the disposable WorkBuddy first-query fixture aligned with its good case."""

import ast
import re
import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
HARNESS = ROOT / "scripts" / "test-workbuddy-self-service-identity.py"


class WorkBuddySelfServiceFixtureTests(unittest.TestCase):
    def test_orders_fixture_requires_a_second_mcp_page(self):
        """The documented first-use query is three rows at a page size of two."""
        tree = ast.parse(HARNESS.read_text(encoding="utf-8"), filename=str(HARNESS))
        statements = []
        for node in ast.walk(tree):
            if not isinstance(node, ast.Assign):
                continue
            if not any(isinstance(target, ast.Name) and target.id == "sql" for target in node.targets):
                continue
            if not isinstance(node.value, ast.Constant) or not isinstance(node.value.value, str):
                continue
            if "CREATE TABLE public.orders" in node.value.value:
                statements.append(node.value.value)

        self.assertEqual(len(statements), 1, "orders fixture SQL must be unambiguous")
        match = re.search(r"INSERT INTO public\.orders VALUES(?P<rows>[^;]+);", statements[0])
        self.assertIsNotNone(match, "orders fixture insert missing")
        self.assertEqual(
            match.group("rows"),
            "(1,'paid'),(2,'pending'),(3,'fulfilled')",
            "the two-row first page must have one deterministic continuation row",
        )

    def test_proxy_fixture_keeps_the_signup_route_marker(self):
        """The harness splices /register/start and /account/start before this exact line."""
        tree = ast.parse(HARNESS.read_text(encoding="utf-8"), filename=str(HARNESS))
        markers = [
            node.value.value
            for node in ast.walk(tree)
            if isinstance(node, ast.Assign)
            and any(isinstance(target, ast.Name) and target.id == "marker" for target in node.targets)
            and isinstance(node.value, ast.Constant)
            and isinstance(node.value.value, str)
        ]

        self.assertEqual(len(markers), 1, "proxy route marker must be unambiguous")
        fixture = (ROOT / "scripts" / "fixtures" / "workbuddy-identity-proxy.conf").read_text(encoding="utf-8")
        self.assertEqual(
            fixture.count(markers[0]),
            1,
            "the identity proxy fixture no longer contains the harness route marker; "
            "update the harness when changing its /mcp block",
        )


if __name__ == "__main__":
    unittest.main()
