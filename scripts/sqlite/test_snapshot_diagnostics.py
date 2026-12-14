import contextlib
import io
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import traceback
import unittest
from unittest.mock import patch

import volume_snapshot as snapshot


class ComposeDiagnosticsTest(unittest.TestCase):
    marker = "SYNTHETIC_SECRET_DO_NOT_PRINT"

    def error_for(self, args, *, stderr=b"", failure=None):
        stdout, error_output = io.StringIO(), io.StringIO()
        result = subprocess.CompletedProcess([], 1, stdout=self.marker.encode(), stderr=stderr)
        effect = failure if failure is not None else None
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(error_output), \
             patch.object(snapshot.subprocess, "run", return_value=result, side_effect=effect):
            with self.assertRaises(snapshot.SnapshotError) as caught:
                snapshot.compose(self.marker, args)
        rendered = "".join(traceback.format_exception(caught.exception))
        for output in (str(caught.exception), stdout.getvalue(), error_output.getvalue(), rendered):
            self.assertNotIn(self.marker, output)
        return str(caught.exception)

    def test_missing_docker_and_permission_failure(self):
        missing = self.error_for(["ps"], failure=FileNotFoundError(self.marker))
        self.assertIn("Docker executable was not found", missing)
        denied = self.error_for(["ps"], failure=PermissionError(self.marker))
        self.assertIn("executable permissions", denied)

    def test_unavailable_daemon_is_reported_without_raw_stderr(self):
        error = self.error_for(["ps", "--all"], stderr=("Cannot connect to the Docker daemon " + self.marker).encode())
        self.assertIn("cannot connect to the Docker daemon", error)
        self.assertIn("service inspection", error)

    def test_denied_daemon_access_has_permissions_guidance(self):
        error = self.error_for(["ps"], stderr=("permission denied while trying to connect to the Docker daemon socket " + self.marker).encode())
        self.assertIn("access to the Docker daemon was denied", error)
        self.assertIn("permissions", error)

    def test_missing_compose_plugin_has_install_guidance(self):
        error = self.error_for(["config"], stderr=("docker: 'compose' is not a docker command " + self.marker).encode())
        self.assertIn("Docker Compose is unavailable", error)

    def test_missing_image_is_distinguished_from_helper_failure(self):
        args = ["run", "--pull", "never", "api", "sqlite-metadata", "backup", self.marker]
        missing = self.error_for(args, stderr=("Error response from daemon: No such image: " + self.marker).encode())
        self.assertIn("required local SQLite image was not found", missing)
        failed = self.error_for(args, stderr=("helper failure: " + self.marker).encode())
        self.assertIn("snapshot backup helper could not start or complete", failed)
        self.assertIn("metadata path", failed)

    def test_restore_and_transfer_errors_identify_operation(self):
        restore = self.error_for(["run", "api", "sqlite-metadata", "restore", self.marker], stderr=self.marker.encode())
        self.assertIn("snapshot restore helper", restore)
        exported = self.error_for(["run", "--entrypoint", "cat", "api", self.marker], stderr=self.marker.encode())
        self.assertIn("snapshot export", exported)
        imported = self.error_for(["run", "--entrypoint", "sh", "api", self.marker], stderr=self.marker.encode())
        self.assertIn("snapshot import", imported)
        cleanup = self.error_for(["run", "--entrypoint", "rm", "api", self.marker], stderr=self.marker.encode())
        self.assertIn("temporary snapshot cleanup", cleanup)

    def test_bad_configuration_and_unknown_errors_have_safe_fallbacks(self):
        config = self.error_for(["config", "--format", "json"], stderr=("bad yaml " + self.marker).encode())
        self.assertIn("configuration could not be read", config)
        inspection = self.error_for(["ps"], stderr=b"\xff" + self.marker.encode())
        self.assertIn("service inspection failed", inspection)
        unknown = self.error_for(["something-unexpected", self.marker], stderr=self.marker.encode())
        self.assertIn("SQLite Compose operation failed", unknown)

    def test_timeout_has_operation_and_does_not_expose_cause(self):
        timeout = subprocess.TimeoutExpired(self.marker, 10, output=self.marker, stderr=self.marker)
        error = self.error_for(["run", "api", "sqlite-metadata", "restore"], failure=timeout)
        self.assertIn("snapshot restore helper timed out", error)
        self.assertIn("inspect the project and volume", error)

    def test_cli_failure_exits_nonzero_and_hides_raw_output(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            fake_docker = root / "docker"
            fake_docker.write_text(
                "#!/bin/sh\n"
                "printf '" + self.marker + "\\n'\n"
                "printf 'Cannot connect to the Docker daemon " + self.marker + "\\n' >&2\n"
                "exit 1\n", encoding="utf-8")
            fake_docker.chmod(0o700)
            env_file = root / "profile.env"
            env_file.write_text("SYNTHETIC=1\n", encoding="utf-8")
            output = root / "backup.sqlite"
            env = dict(os.environ, PATH=str(root))
            result = subprocess.run(
                [sys.executable, str(Path(snapshot.__file__)), "--env-file", str(env_file), "backup", str(output)],
                env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False, timeout=10)
            self.assertEqual(result.returncode, 1)
            self.assertIn(b"cannot connect to the Docker daemon", result.stderr)
            self.assertNotIn(self.marker.encode(), result.stdout + result.stderr)
            self.assertFalse(output.exists())

    def test_failed_export_removes_partial_output_and_owned_temporary_file(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            env_file = root / "profile.env"
            env_file.write_text("SYNTHETIC=1\n", encoding="utf-8")
            destination = root / "backup.sqlite"
            calls = []

            def fake_compose(_project, args, *, stdin=None, stdout=subprocess.PIPE):
                calls.append(args)
                if args[0] == "run" and "cat" in args:
                    stdout.write(self.marker.encode())
                    raise snapshot.SnapshotError("SQLite snapshot export could not complete")
                return b""

            argv = ["volume_snapshot.py", "--env-file", str(env_file), "backup", str(destination)]
            with patch.object(sys, "argv", argv), patch.object(snapshot, "current_database", return_value="metadata.sqlite"), \
                 patch.object(snapshot, "ENV_FILE", snapshot.ENV_FILE), \
                 patch.object(snapshot, "TRANSFER_TIMEOUT", snapshot.TRANSFER_TIMEOUT), \
                 patch.object(snapshot, "compose", side_effect=fake_compose):
                with self.assertRaises(snapshot.SnapshotError) as caught:
                    snapshot.main()
            self.assertNotIn(self.marker, str(caught.exception))
            self.assertFalse(destination.exists())
            self.assertTrue(any("rm" in args for args in calls))

    def test_existing_backup_is_never_overwritten(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            env_file = root / "profile.env"
            env_file.write_text("SYNTHETIC=1\n", encoding="utf-8")
            destination = root / "backup.sqlite"
            destination.write_bytes(b"existing protected snapshot")
            argv = ["volume_snapshot.py", "--env-file", str(env_file), "backup", str(destination)]
            with patch.object(sys, "argv", argv), patch.object(snapshot, "current_database", return_value="metadata.sqlite"), \
                 patch.object(snapshot, "ENV_FILE", snapshot.ENV_FILE), \
                 patch.object(snapshot, "TRANSFER_TIMEOUT", snapshot.TRANSFER_TIMEOUT), \
                 patch.object(snapshot, "run") as run:
                with self.assertRaises(FileExistsError):
                    snapshot.main()
            run.assert_not_called()
            self.assertEqual(destination.read_bytes(), b"existing protected snapshot")


if __name__ == "__main__":
    unittest.main()
