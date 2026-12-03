"""Keep current release-status prose aligned with the closed #442 tracker."""

from pathlib import Path
import unittest


ROOT = Path(__file__).resolve().parents[2]
CURRENT_STATUS_DOCS = (
    ROOT / "docs/mcp-deployment.md",
    ROOT / "docs/operations/release-artifact-provenance.md",
    ROOT / "docs/plans/gateway-delivery.md",
    ROOT / "docs/product/first-adopter-profile.md",
    ROOT / "docs/releases/v2.1.0-preview.1-candidate.md",
    ROOT / "docs/releasing.md",
    ROOT / "docs/roadmap.md",
)


class ReleaseStatusDocumentationTests(unittest.TestCase):
    def test_closed_release_tracker_is_not_described_as_open(self):
        stale = (
            "#442 remains open",
            "issue #442 remains open",
            "The issue remains open for first-adopter evidence",
        )
        for document in CURRENT_STATUS_DOCS:
            with self.subTest(document=document):
                contents = document.read_text(encoding="utf-8")
                self.assertIn("#442", contents)
                for phrase in stale:
                    self.assertNotIn(phrase, contents)

    def test_roadmap_points_to_current_preview_and_pending_evidence(self):
        roadmap = (ROOT / "docs/roadmap.md").read_text(encoding="utf-8")
        self.assertIn("v2.1.0-preview.3", roadmap)
        self.assertIn("#442 closed on 2026-12-02", roadmap)
        self.assertIn("#446 remains open", roadmap)
        self.assertIn("#458", roadmap)


if __name__ == "__main__":
    unittest.main()
