import sys
import tempfile
import unittest
from pathlib import Path


sys.path.insert(0, str(Path(__file__).resolve().parent))

from container_image_inventory import ROOT, build_inventory, collect_image_references, main, render_markdown


class ContainerImageInventoryTests(unittest.TestCase):
    def test_checked_in_inventory_covers_build_deployment_and_ci(self):
        inventory = build_inventory(ROOT, "checked-in-test")
        records = inventory["references"]

        self.assertEqual(records, sorted(records, key=lambda item: (item["path"], item["line"], item["reference"], item["surface"])))
        self.assertEqual(inventory["summary"]["total_references"], len(records))
        self.assertTrue(inventory["summary"]["implicit_docker_hub_references"])

        self.assertIn(
            {
                "path": "Dockerfile",
                "line": 2,
                "surface": "build-base",
                "reference": "golang:1.26.1",
                "registry": "docker.io",
                "registry_resolution": "implicit-default-registry",
                "digest_pinned": False,
            },
            records,
        )
        self.assertTrue(
            any(
                record["path"] == "deploy/mcp/docker-compose.yml"
                and record["reference"].startswith("mysql:8.4.13@sha256:")
                and record["surface"] == "deployment"
                for record in records
            )
        )
        self.assertTrue(
            any(
                record["path"] == ".github/workflows/go.yml"
                and record["reference"].startswith("postgres:17-alpine@sha256:")
                and record["surface"] == "ci"
                for record in records
            )
        )

        markdown = render_markdown(inventory)
        self.assertIn("Source revision: `checked-in-test`", markdown)
        self.assertIn("deploy/mcp/docker-compose.yml", markdown)

    def test_explicit_implicit_and_templated_references_are_distinguished(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "Dockerfile").write_text(
                "FROM --platform=linux/amd64 ghcr.io/example/base:1@sha256:" + "a" * 64 + "\n",
                encoding="utf-8",
            )
            deploy = root / "deploy" / "sample.yml"
            deploy.parent.mkdir(parents=True)
            deploy.write_text(
                "services:\n  database:\n    image: postgres:17\n  app:\n    image: ${APP_IMAGE}\n",
                encoding="utf-8",
            )
            workflow = root / ".github" / "workflows" / "check.yml"
            workflow.parent.mkdir(parents=True)
            workflow.write_text("jobs:\n  test:\n    image: quay.io/example/check:2\n", encoding="utf-8")

            records = [record.__dict__ for record in collect_image_references(root)]

        self.assertEqual(
            records,
            [
                {
                    "path": ".github/workflows/check.yml",
                    "line": 3,
                    "surface": "ci",
                    "reference": "quay.io/example/check:2",
                    "registry": "quay.io",
                    "registry_resolution": "explicit-registry",
                    "digest_pinned": False,
                },
                {
                    "path": "Dockerfile",
                    "line": 1,
                    "surface": "build-base",
                    "reference": "ghcr.io/example/base:1@sha256:" + "a" * 64,
                    "registry": "ghcr.io",
                    "registry_resolution": "explicit-registry",
                    "digest_pinned": True,
                },
                {
                    "path": "deploy/sample.yml",
                    "line": 3,
                    "surface": "deployment",
                    "reference": "postgres:17",
                    "registry": "docker.io",
                    "registry_resolution": "implicit-default-registry",
                    "digest_pinned": False,
                },
                {
                    "path": "deploy/sample.yml",
                    "line": 5,
                    "surface": "deployment",
                    "reference": "${APP_IMAGE}",
                    "registry": None,
                    "registry_resolution": "templated-at-render-time",
                    "digest_pinned": False,
                },
            ],
        )

    def test_cli_writes_requested_output(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / "nested" / "inventory.md"
            exit_code = main(
                [
                    "--source-revision",
                    "test-output-revision",
                    "--format",
                    "markdown",
                    "--output",
                    str(output),
                ]
            )
            self.assertEqual(exit_code, 0)
            contents = output.read_text(encoding="utf-8")

        self.assertIn("Source revision: `test-output-revision`", contents)
        self.assertIn("Dockerfile", contents)


if __name__ == "__main__":
    unittest.main()
