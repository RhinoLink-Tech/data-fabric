#!/usr/bin/env python3
"""Back up and restore the experimental SQLite Compose metadata volume."""
import argparse
import json
import os
from pathlib import Path
import re
import secrets
import stat
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
VOLUME = "/var/lib/data-fabric"
ENV_FILE = ROOT / "deploy/sqlite/.env"
TRANSFER_TIMEOUT = 600
INSPECTION_TIMEOUT = 30


class SnapshotError(Exception):
    pass


# Compose container states that cannot touch the metadata volume until an
# operator acts. Running, paused and restarting can all read or write it:
# a paused container resumes and a restarting one comes back on its own.
STOPPED_STATES = frozenset({"exited", "created", "dead", "stopped"})


def compose(project, args, *, stdin=None, stdout=subprocess.PIPE):
    command = ["docker", "compose", "--project-name", project, "--env-file", str(ENV_FILE), "--file",
               str(ROOT / "deploy/sqlite/compose.yml"), *args]
    try:
        timeout = TRANSFER_TIMEOUT if args and args[0] == "run" else INSPECTION_TIMEOUT
        result = subprocess.run(command, stdin=stdin, stdout=stdout,
                                stderr=subprocess.PIPE, check=False, timeout=timeout)
    except subprocess.TimeoutExpired as exc:
        raise SnapshotError("Docker Compose timed out; inspect the project and volume before retrying") from exc
    except OSError as exc:
        raise SnapshotError("Docker Compose could not be started") from exc
    if result.returncode:
        # Compose diagnostics can contain configuration values; do not echo them.
        raise SnapshotError("Docker Compose operation failed; check Docker and the profile configuration")
    return result.stdout


def run(project, *args, stdin=None, stdout=subprocess.PIPE):
    return compose(project, ["run", "--rm", "--no-deps", "--pull", "never", "-T", "api", *args],
                   stdin=stdin, stdout=stdout)


def remove_temporary(project, name):
    compose(project, ["run", "--rm", "--no-deps", "--pull", "never", "-T", "--entrypoint", "rm",
                      "api", "-f", "--", f"{VOLUME}/{name}"])


def validate_local_parent(path):
    parent = path.parent.resolve(strict=True)
    info = parent.stat()
    if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o077:
        raise SnapshotError("backup directory must be owned by the current user and mode 0700 or stricter")


def service_states(project):
    """Map every Compose service of the project to its current container state."""
    raw = compose(project, ["ps", "--all", "--format", "json"]).decode().strip()
    if not raw:
        return {}
    try:
        parsed = json.loads(raw) if raw.lstrip().startswith("[") else [
            json.loads(line) for line in raw.splitlines() if line.strip()]
    except ValueError as exc:
        raise SnapshotError("cannot inspect Compose service states") from exc
    states = {}
    for item in parsed:
        if not isinstance(item, dict):
            raise SnapshotError("cannot inspect Compose service states")
        # A service may have several containers; retain each distinct container
        # so an exited instance cannot hide a paused or restarting instance.
        name = item.get("Name") or item.get("ID") or item.get("Service")
        state = str(item.get("State") or "").strip().lower()
        if not name or not state:
            raise SnapshotError("cannot inspect Compose service states")
        if str(name) in states:
            raise SnapshotError("cannot inspect duplicate Compose container states")
        states[str(name)] = state
    return states


def describe(states):
    return ", ".join(f"{name} ({state})" for name, state in sorted(states.items()))


def require_stopped(project):
    """Refuse restore while any container of the project can still reach the volume."""
    blocking = {name: state for name, state in service_states(project).items()
                if state not in STOPPED_STATES}
    if blocking:
        raise SnapshotError(
            f"Compose services are not stopped: {describe(blocking)}; "
            "stop and remove them before restoring")


def require_no_live_uninspectable(project):
    """Fail closed on backup when a live-but-not-running container blocks drift checks."""
    live = {name: state for name, state in service_states(project).items()
            if state != "running" and state not in STOPPED_STATES}
    if live:
        raise SnapshotError(
            f"cannot verify the metadata path and volume while services are paused or restarting: "
            f"{describe(live)}; stop or remove them before backup")


def current_database(project):
    """Resolve the configured path and reject drift from running Compose services."""
    require_no_live_uninspectable(project)
    try:
        config = json.loads(compose(project, ["config", "--format", "json"]))
        configured = config["services"]["api"]["environment"]["DATABASE_SQLITE_PATH"]
        if config["services"]["mcp"]["environment"]["DATABASE_SQLITE_PATH"] != configured:
            raise SnapshotError("API and MCP metadata paths differ")
    except (ValueError, KeyError, TypeError) as exc:
        raise SnapshotError("cannot resolve the Compose metadata path") from exc
    if not isinstance(configured, str) or not configured.startswith(VOLUME + "/"):
        raise SnapshotError("configured metadata must be a file directly in the metadata volume")
    name = configured[len(VOLUME) + 1:]
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*\.sqlite", name):
        raise SnapshotError("configured metadata must be a simple .sqlite filename")
    for service in ("api", "mcp"):
        ids = compose(project, ["ps", "--status", "running", "-q", service]).decode().split()
        if len(ids) > 1:
            raise SnapshotError("multiple service instances are not supported by this single-host profile")
        if not ids:
            continue
        try:
            inspected = subprocess.run(["docker", "inspect", ids[0]], stdout=subprocess.PIPE,
                                       stderr=subprocess.PIPE, check=True, timeout=INSPECTION_TIMEOUT)
            container = json.loads(inspected.stdout)[0]
            values = dict(item.split("=", 1) for item in container["Config"]["Env"] if "=" in item)
            mounts = [mount for mount in container["Mounts"] if mount.get("Destination") == VOLUME]
        except (OSError, subprocess.SubprocessError, ValueError, KeyError, TypeError, IndexError) as exc:
            raise SnapshotError("cannot inspect the running Compose service") from exc
        if values.get("DATABASE_SQLITE_PATH") != configured:
            raise SnapshotError("running service metadata path differs from current Compose configuration; reconcile before backup")
        if len(mounts) != 1 or mounts[0].get("Type") != "volume" or mounts[0].get("Name") != project + "_metadata":
            raise SnapshotError("running service metadata volume differs from the selected project")
    return name


def main():
    global ENV_FILE, TRANSFER_TIMEOUT
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--project-name", default="data-fabric-sqlite")
    parser.add_argument("--env-file", type=Path, default=ENV_FILE, help="original private profile configuration")
    parser.add_argument("--database", help="expected current database filename in the metadata volume")
    parser.add_argument("--timeout-seconds", type=int, default=600,
                        help="maximum seconds per snapshot transfer (default: 600)")
    sub = parser.add_subparsers(dest="action", required=True)
    backup = sub.add_parser("backup")
    backup.add_argument("output", type=Path)
    restore = sub.add_parser("restore")
    restore.add_argument("input", type=Path)
    restore.add_argument("--output-name", required=True, help="new database filename in the metadata volume")
    args = parser.parse_args()
    if args.timeout_seconds < 1 or args.timeout_seconds > 86400:
        raise SnapshotError("timeout must be between 1 and 86400 seconds")
    TRANSFER_TIMEOUT = args.timeout_seconds
    ENV_FILE = args.env_file.expanduser().resolve(strict=True)
    if not re.fullmatch(r"[a-z0-9][a-z0-9_-]*", args.project_name):
        raise SnapshotError("invalid Compose project name")
    def filename(value):
        if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*\.sqlite", value):
            raise SnapshotError("database names must be simple .sqlite filenames")
        return value
    temporary = ".snapshot-" + secrets.token_hex(16) + ".sqlite"
    if args.action == "backup":
        source_name = current_database(args.project_name)
        if args.database is not None and filename(args.database) != source_name:
            raise SnapshotError("requested database differs from the current Compose configuration")
        validate_local_parent(args.output)
        fd = os.open(args.output, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        created = False
        try:
            run(args.project_name, "sqlite-metadata", "backup", "--source", f"{VOLUME}/{source_name}",
                "--output", f"{VOLUME}/{temporary}")
            created = True
            with os.fdopen(fd, "wb") as output:
                fd = -1
                compose(args.project_name, ["run", "--rm", "--no-deps", "--pull", "never", "-T", "--entrypoint", "cat", "api", f"{VOLUME}/{temporary}"], stdout=output)
                output.flush()
                os.fsync(output.fileno())
        except BaseException:
            if fd != -1:
                os.close(fd)
            args.output.unlink(missing_ok=True)
            raise
        finally:
            if created:
                remove_temporary(args.project_name, temporary)
        print("Snapshot saved. Back up the original credential keys separately.")
    else:
        output_name = filename(args.output_name)
        require_stopped(args.project_name)
        flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0)
        fd = os.open(args.input, flags)
        created = False
        try:
            if not stat.S_ISREG(os.fstat(fd).st_mode):
                raise SnapshotError("snapshot must be a regular file")
            with os.fdopen(fd, "rb") as inp:
                fd = -1
                # A random temporary name plus shell noclobber avoids replacing volume files.
                compose(args.project_name, ["run", "--rm", "--no-deps", "--pull", "never", "-T", "--entrypoint", "sh", "api", "-c",
                    'umask 077; set -C; cat > "$1"', "sh", f"{VOLUME}/{temporary}"], stdin=inp)
                created = True
            run(args.project_name, "sqlite-metadata", "restore", "--source", f"{VOLUME}/{temporary}",
                "--output", f"{VOLUME}/{output_name}")
        finally:
            if fd != -1:
                os.close(fd)
            if created:
                remove_temporary(args.project_name, temporary)
        print(f"Restored to {VOLUME}/{output_name}; use the original credential keyring before starting services.")


if __name__ == "__main__":
    try:
        main()
    except (SnapshotError, OSError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        sys.exit(1)
