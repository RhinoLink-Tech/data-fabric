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
CHINESE_STATUS_DOCS = (
    ROOT / "docs/mcp-deployment-zh.md",
    ROOT / "docs/releases/v2.1.0-preview.1-candidate-zh.md",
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

    def test_roadmap_points_to_formal_release_and_recorded_evidence(self):
        roadmap = (ROOT / "docs/roadmap.md").read_text(encoding="utf-8")
        self.assertIn("releases/tag/v2.1.0)", roadmap)
        self.assertIn("v2.1.0-preview.3", roadmap)
        self.assertIn("#442 closed on 2026-12-02", roadmap)
        self.assertIn("#446", roadmap)
        self.assertNotIn("#446 remains open", roadmap)
        self.assertIn("#458", roadmap)
        self.assertNotIn("Stable remains v2.0.0", roadmap)

    def test_formal_install_guides_are_discoverable_in_both_languages(self):
        entry_points = (
            ("README.md", "docs/releases/v2.1.0-install.md"),
            ("README_zh.md", "docs/releases/v2.1.0-install-zh.md"),
            ("docs/mcp-deployment.md", "releases/v2.1.0-install.md"),
            ("docs/mcp-deployment-zh.md", "releases/v2.1.0-install-zh.md"),
        )
        for document, link in entry_points:
            with self.subTest(document=document):
                path = ROOT / document
                self.assertIn(f"]({link})", path.read_text(encoding="utf-8"))
                self.assertTrue((path.parent / link).is_file())

    def test_current_first_adopter_profile_does_not_deny_accepted_evidence(self):
        profile = (ROOT / "docs/product/first-adopter-profile.md").read_text(encoding="utf-8")
        self.assertIn("releases/tag/v2.1.0", profile)
        self.assertIn("#458", profile)
        self.assertNotIn("no external team has validated", profile)
        self.assertNotIn("#446 remains open", profile)
        self.assertNotIn("v2.0.0 remains the latest stable", profile)

    def test_roadmap_records_m4_terminal_boundaries_without_false_claims(self):
        roadmap = (ROOT / "docs/roadmap.md").read_text(encoding="utf-8")
        self.assertIn("#456 release gate is accepted", roadmap)
        self.assertIn("#459 ends in an explicit Change/defer decision", roadmap)
        self.assertIn("no paid offer, sale, SLA, or demand claim exists", roadmap)
        self.assertNotIn("awaits an approved fixed-model run", roadmap)
        self.assertNotIn("awaits a real decision-maker response", roadmap)

    def test_commercial_scope_change_is_explicitly_noncommercial(self):
        english = (ROOT / "docs/commercial/pilot-offer-decision.md").read_text(encoding="utf-8")
        chinese = (ROOT / "docs/commercial/pilot-offer-decision-zh.md").read_text(encoding="utf-8")
        self.assertIn("## Maintainer scope-adjustment decision — 2026-12-08", english)
        self.assertIn("Decision: Change — defer paid-adoption validation", english)
        self.assertIn("No concrete offer was sent or reviewed", english)
        self.assertIn("not evidence that the purchasing hypothesis", english)
        self.assertIn("## 维护者范围调整决定（2026-12-08）", chinese)
        self.assertIn("调整——本产品周期暂缓付费采用验证", chinese)
        self.assertIn("没有向买方发送或由买方审阅的具体报价", chinese)

    def test_chinese_docs_separate_closed_release_from_adoption_evidence(self):
        stale = (
            "#442 仍开放",
            "issue #442 仍开放",
            "#442 仍在跟踪首个采用者证据",
            "外部首次使用仍由 [#442]",
        )
        for document in CHINESE_STATUS_DOCS:
            with self.subTest(document=document):
                contents = document.read_text(encoding="utf-8")
                self.assertIn("#442 已于 2026-12-02 关闭", contents)
                self.assertIn("#446", contents)
                self.assertIn("#458", contents)
                for phrase in stale:
                    self.assertNotIn(phrase, contents)


if __name__ == "__main__":
    unittest.main()
