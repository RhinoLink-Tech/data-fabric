"""Keep published Codex OAuth instructions aligned with the deployed client."""

from pathlib import Path
import tomllib
import unittest


ROOT = Path(__file__).resolve().parents[2]
NATIVE_CLIENT_ID = "data-fabric-codex"
RETIRED_CLIENT_ID = "data-fabric-native-client"
DOCUMENTS = (
    ROOT / "docs" / "agent-skill.md",
    ROOT / "docs" / "agent-skill-zh.md",
    ROOT / "docs" / "mcp-oauth-discovery.md",
)
EXAMPLE = ROOT / "examples" / "mcp-clients" / "codex-oauth.config.toml"


class NativeOAuthDocumentationTests(unittest.TestCase):
    def test_copyable_native_client_instructions_use_deployed_client_id(self):
        for path in DOCUMENTS:
            with self.subTest(path=path):
                text = path.read_text(encoding="utf-8")
                self.assertIn(NATIVE_CLIENT_ID, text)
                self.assertNotIn(RETIRED_CLIENT_ID, text)

    def test_static_example_uses_deployed_public_client_without_credentials(self):
        payload = tomllib.loads(EXAMPLE.read_text(encoding="utf-8"))
        oauth = payload["mcp_servers"]["data-fabric"]["oauth"]
        self.assertEqual(oauth, {"client_id": NATIVE_CLIENT_ID})
        self.assertNotIn(RETIRED_CLIENT_ID, EXAMPLE.read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
