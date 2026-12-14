import json
import io
import subprocess
import unittest
from contextlib import redirect_stderr
from pathlib import Path
from unittest.mock import patch

import volume_snapshot as snapshot


class SourceSelectionTest(unittest.TestCase):
    def test_cleanup_failure_preserves_original_error(self):
        output = io.StringIO()
        with patch.object(snapshot, "remove_temporary", side_effect=snapshot.SnapshotError("secret")), redirect_stderr(output):
            with self.assertRaisesRegex(ValueError, "original failure"):
                try:
                    raise ValueError("original failure")
                finally:
                    snapshot.finish_temporary_cleanup("sample", ".snapshot-test.sqlite")
        self.assertIn(".snapshot-test.sqlite", output.getvalue())
        self.assertNotIn("secret", output.getvalue())

    def test_cleanup_failure_after_success_is_actionable(self):
        with patch.object(snapshot, "remove_temporary", side_effect=snapshot.SnapshotError("secret")):
            with self.assertRaises(snapshot.SnapshotError) as caught:
                snapshot.finish_temporary_cleanup("sample", ".snapshot-test.sqlite")
        self.assertIn(".snapshot-test.sqlite", str(caught.exception))
        self.assertNotIn("secret", str(caught.exception))

    def test_compose_timeout_is_sanitized_and_bounded(self):
        with patch.object(snapshot.subprocess, "run", side_effect=subprocess.TimeoutExpired("secret-value", 30)) as run:
            with self.assertRaises(snapshot.SnapshotError) as error:
                snapshot.compose("sample", ["config", "--format", "json"])
        self.assertNotIn("secret-value", str(error.exception))
        self.assertEqual(run.call_args.kwargs["timeout"], snapshot.INSPECTION_TIMEOUT)

    def test_transfer_uses_configurable_timeout(self):
        result = subprocess.CompletedProcess([], 0, stdout=b"")
        with patch.object(snapshot.subprocess, "run", return_value=result) as run:
            snapshot.run("sample", "sqlite-metadata", "backup")
        self.assertEqual(run.call_args.kwargs["timeout"], snapshot.TRANSFER_TIMEOUT)

    def test_inspect_timeout_fails_closed(self):
        states = b'[{"Service":"api","State":"running"}]'
        with patch.object(snapshot, "compose", side_effect=[states, self.config("/var/lib/data-fabric/current.sqlite"), b"container"]), \
             patch.object(snapshot.subprocess, "run", side_effect=subprocess.TimeoutExpired("secret-value", 30)) as run:
            with self.assertRaises(snapshot.SnapshotError) as error:
                snapshot.current_database("sample")
        self.assertNotIn("secret-value", str(error.exception))
        self.assertEqual(run.call_args.kwargs["timeout"], snapshot.INSPECTION_TIMEOUT)

    def config(self, path):
        service = {"environment": {"DATABASE_SQLITE_PATH": path}}
        return json.dumps({"services": {"api": service, "mcp": service}}).encode()

    def test_stopped_profile_uses_configured_restored_file(self):
        with patch.object(snapshot, "compose", side_effect=[b"", self.config("/var/lib/data-fabric/restored.sqlite"), b"", b""]):
            self.assertEqual(snapshot.current_database("sample"), "restored.sqlite")

    def test_running_service_with_stale_path_is_rejected(self):
        container = [{"Config": {"Env": ["DATABASE_SQLITE_PATH=/var/lib/data-fabric/old.sqlite"]},
                      "Mounts": [{"Destination": snapshot.VOLUME, "Type": "volume", "Name": "sample_metadata"}]}]
        completed = subprocess.CompletedProcess([], 0, stdout=json.dumps(container).encode())
        with patch.object(snapshot, "compose", side_effect=[b"", self.config("/var/lib/data-fabric/restored.sqlite"), b"container"]), \
             patch.object(snapshot.subprocess, "run", return_value=completed):
            with self.assertRaisesRegex(snapshot.SnapshotError, "differs"):
                snapshot.current_database("sample")

    def test_path_outside_volume_is_rejected(self):
        with patch.object(snapshot, "compose", return_value=self.config("/tmp/metadata.sqlite")):
            with self.assertRaises(snapshot.SnapshotError):
                snapshot.current_database("sample")


if __name__ == "__main__":
    unittest.main()


class FakeCompose:
    """Answer the Compose queries both the old and the new guard make."""

    def __init__(self, states):
        self.states = states
        self.calls = []

    def __call__(self, project, args, *, stdin=None, stdout=subprocess.PIPE):
        self.calls.append(list(args))
        if args[0] == "ps":
            if "--format" in args:
                return "".join(json.dumps(item) + "\n" for item in self.states).encode()
            if "--status" in args:
                state = args[args.index("--status") + 1]
                return "".join(item["Service"] + "\n" for item in self.states if item["State"] == state).encode()
            if "--services" in args:
                return "".join(item["Service"] + "\n" for item in self.states).encode()
        return b""


class StoppedStateGuardTest(unittest.TestCase):
    def config(self):
        service = {"environment": {"DATABASE_SQLITE_PATH": "/var/lib/data-fabric/current.sqlite"}}
        return json.dumps({"services": {"api": service, "mcp": service}}).encode()

    def restore(self, states):
        import tempfile
        from unittest.mock import patch
        import sys
        with tempfile.TemporaryDirectory() as work:
            env_file = Path(work) / "profile.env"
            env_file.write_text("X=1\n")
            snapshot_file = Path(work) / "snapshot.sqlite"
            snapshot_file.write_bytes(b"SQLite format 3\x00")
            fake = FakeCompose(states)
            argv = ["volume_snapshot.py", "--env-file", str(env_file),
                    "restore", str(snapshot_file), "--output-name", "restored.sqlite"]
            with patch.object(snapshot, "compose", fake), patch.object(sys, "argv", argv):
                snapshot.main()
        return fake

    def test_running_service_refuses_restore(self):
        with self.assertRaisesRegex(snapshot.SnapshotError, "stop"):
            self.restore([{"Service": "api", "State": "running"}])

    def test_paused_service_refuses_restore(self):
        with self.assertRaisesRegex(snapshot.SnapshotError, "paused|restarting|not stopped"):
            self.restore([{"Service": "api", "State": "paused"}])

    def test_restarting_service_refuses_restore(self):
        with self.assertRaisesRegex(snapshot.SnapshotError, "paused|restarting|not stopped"):
            self.restore([{"Service": "mcp", "State": "restarting"}])

    def test_exited_service_allows_restore(self):
        self.restore([{"Service": "api", "State": "exited"}, {"Service": "mcp", "State": "exited"}])

    def test_missing_services_allow_restore(self):
        self.restore([])

    def test_multiple_containers_cannot_hide_live_service(self):
        for states in (
            [{"Service": "api", "Name": "api-1", "State": "paused"}, {"Service": "api", "Name": "api-2", "State": "exited"}],
            [{"Service": "api", "Name": "api-1", "State": "restarting"}, {"Service": "api", "Name": "api-2", "State": "exited"}],
        ):
            with self.subTest(states=states), self.assertRaises(snapshot.SnapshotError):
                self.restore(states)

    def test_backup_rejects_live_container_among_exited_instances(self):
        fake = FakeCompose([{"Service": "api", "Name": "api-1", "State": "paused"},
                            {"Service": "api", "Name": "api-2", "State": "exited"}])
        with patch.object(snapshot, "compose", fake), self.assertRaises(snapshot.SnapshotError):
            snapshot.current_database("sample")

    def test_duplicate_unidentified_container_fails_closed(self):
        fake = FakeCompose([{"Service": "api", "State": "paused"},
                            {"Service": "api", "State": "exited"}])
        with patch.object(snapshot, "compose", fake), self.assertRaises(snapshot.SnapshotError):
            snapshot.service_states("sample")

    def test_paused_service_fails_backup_closed(self):
        fake = FakeCompose([{"Service": "api", "State": "paused"}])
        with patch.object(snapshot, "compose", fake):
            with self.assertRaisesRegex(snapshot.SnapshotError, "paused|restarting|inspect"):
                snapshot.current_database("sample")
