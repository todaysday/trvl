#!/usr/bin/env python3
"""One-time migration of fork source switches into trvl's provider state.

Run with the service stopped, as its data owner, before deploying the new trvl.
The connection file and provider state must be in the same protected data dir.
"""

import fcntl
import json
import os
import sys
import tempfile
from pathlib import Path

SOURCES = {"openbnb", "ghotels", "pricewin", "virail", "go2trip", "hotelscombined", "12go"}


def write_atomic(path: Path, value: dict) -> None:
    fd, temporary = tempfile.mkstemp(prefix=".provider-migration-", dir=path.parent)
    try:
        with os.fdopen(fd, "w") as file:
            os.fchmod(file.fileno(), 0o600)
            json.dump(value, file, ensure_ascii=False, indent=2)
            file.write("\n")
            file.flush()
            os.fsync(file.fileno())
        os.replace(temporary, path)
        directory_fd = os.open(path.parent, os.O_RDONLY)
        try:
            os.fsync(directory_fd)
        finally:
            os.close(directory_fd)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


def migrate(directory: Path) -> None:
    config_path = directory / "mcp-servers.json"
    state_path = directory / "provider-state.json"
    lock_path = directory / "provider-state.json.lock"
    with open(lock_path, "a+") as lock:
        os.chmod(lock_path, 0o600)
        fcntl.flock(lock, fcntl.LOCK_EX)
        config = json.loads(config_path.read_text())
        if not isinstance(config.get("mcpServers"), dict):
            raise ValueError("mcpServers must be an object")
        state = json.loads(state_path.read_text()) if state_path.exists() else {"schema_version": 1, "providers": {}}
        if state.get("providers") is None:
            state["providers"] = {}
        if state.get("schema_version", 1) > 1 or not isinstance(state["providers"], dict):
            raise ValueError("invalid or unsupported provider state")
        changed = False
        for source, entry in config["mcpServers"].items():
            if source not in SOURCES or not isinstance(entry, dict):
                continue
            if any(key.lower() == "enabled" and key != "enabled" for key in entry):
                raise ValueError("source enabled key must use lowercase")
            enabled = entry.get("enabled", True)
            if not isinstance(enabled, bool):
                raise ValueError("source enabled value must be boolean")
            if source not in state["providers"]:
                state["providers"][source] = {"enabled": enabled}
                changed = True
        if changed:
            write_atomic(state_path, state)
        # Remove the old switches only after the new state is durable.
        for source, entry in config["mcpServers"].items():
            if source in SOURCES and isinstance(entry, dict):
                entry.pop("enabled", None)
        write_atomic(config_path, config)


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit("usage: migrate-fork-source-state.py DATA_DIR")
    migrate(Path(sys.argv[1]))
    print("Source activation state migrated.")
