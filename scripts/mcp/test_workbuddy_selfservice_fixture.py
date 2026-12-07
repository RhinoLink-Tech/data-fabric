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

    def test_go_integration_step_allows_a_cold_compile(self):
        """A cold `go test` downloads modules and compiles first; the default cap stops it at 35 seconds."""
        tree = ast.parse(HARNESS.read_text(encoding="utf-8"), filename=str(HARNESS))
        steps = [
            node
            for node in ast.walk(tree)
            if isinstance(node, ast.Call) and isinstance(node.func, ast.Name) and node.func.id == "run"
            and node.args and isinstance(node.args[0], ast.List)
            and any(isinstance(item, ast.Constant) and item.value == "./cmd/server" for item in node.args[0].elts)
        ]

        self.assertEqual(len(steps), 1, "the Go integration step must be unambiguous")
        timeout = next((keyword.value for keyword in steps[0].keywords if keyword.arg == "timeout"), None)
        self.assertIsInstance(timeout, ast.Constant, "the Go integration step must set its own timeout")
        self.assertGreaterEqual(
            timeout.value,
            600,
            "a cold download and compile of the cmd/server test binary takes minutes, not 35 seconds",
        )

        helpers = [node for node in ast.walk(tree) if isinstance(node, ast.FunctionDef) and node.name == "run"]
        self.assertEqual(len(helpers), 1, "the subprocess helper must be unambiguous")
        accepts = any(
            isinstance(node, ast.Call)
            and isinstance(node.func, ast.Attribute) and node.func.attr == "pop"
            and isinstance(node.func.value, ast.Name) and node.func.value.id == "kwargs"
            and node.args and isinstance(node.args[0], ast.Constant) and node.args[0].value == "timeout"
            for node in ast.walk(helpers[0])
        )
        self.assertTrue(
            accepts,
            "run() must take a caller-supplied timeout; a fixed keyword fails on a duplicate argument",
        )

    def test_harness_uses_private_bridge_addresses_not_published_loopback_ports(self):
        """The disposable stack must work when Docker host port forwarding is unreachable."""
        source = HARNESS.read_text(encoding="utf-8")

        self.assertIn("def bridge_address(name):", source)
        self.assertIn("DF_SELF_SERVICE_TEST_SOURCE_HOST=pgaddress", source)
        self.assertIn("DF_SELF_SERVICE_TEST_ISSUER_ADDRESS=proxyaddr", source)
        self.assertNotIn("['docker','port'", source)
        self.assertNotIn("'-p','127.0.0.1::", source)
        self.assertIn("bridge_dns[primaryhost]=proxyaddr", source)
        self.assertIn("bridge_dns[actualhost]=actualaddr", source)
        self.assertEqual(source.count("'--pull=never'"), 5)


if __name__ == "__main__":
    unittest.main()
