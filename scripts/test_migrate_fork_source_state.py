import importlib.util
import json
import tempfile
import unittest
from pathlib import Path

spec = importlib.util.spec_from_file_location("migration", Path(__file__).with_name("migrate-fork-source-state.py"))
migration = importlib.util.module_from_spec(spec)
spec.loader.exec_module(migration)


class MigrationTests(unittest.TestCase):
    def test_preserves_switches_secrets_and_existing_registry(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            config = {"mcpServers": {"12go": {"enabled": False}, "openbnb": {"command": "/app/mcp", "env": {"SECRET": "private"}}, "ghotels": {"command": "/app/ghotels"}, "other": {"enabled": False}}}
            state = {"schema_version": 1, "providers": {"native": {"enabled": True}, "openbnb": {"enabled": False}}}
            (directory / "mcp-servers.json").write_text(json.dumps(config))
            (directory / "provider-state.json").write_text(json.dumps(state))
            migration.migrate(directory)
            migration.migrate(directory)
            result = json.loads((directory / "provider-state.json").read_text())
            connections = json.loads((directory / "mcp-servers.json").read_text())
            self.assertFalse(result["providers"]["12go"]["enabled"])
            self.assertFalse(result["providers"]["openbnb"]["enabled"])
            self.assertNotIn("ghotels", result["providers"])
            self.assertEqual(connections["mcpServers"]["ghotels"], config["mcpServers"]["ghotels"])
            self.assertTrue(result["providers"]["native"]["enabled"])
            self.assertEqual(connections["mcpServers"]["openbnb"]["env"]["SECRET"], "private")
            self.assertNotIn("enabled", connections["mcpServers"]["12go"])
            self.assertFalse(connections["mcpServers"]["other"]["enabled"])
            self.assertEqual((directory / "mcp-servers.json").stat().st_mode & 0o777, 0o600)

    def test_invalid_switch_does_not_write_state(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            (directory / "mcp-servers.json").write_text('{"mcpServers":{"12go":{"enabled":"no"}}}')
            with self.assertRaises(ValueError):
                migration.migrate(directory)
            self.assertFalse((directory / "provider-state.json").exists())

    def test_mixed_case_switch_is_not_silently_enabled(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            (directory / "mcp-servers.json").write_text('{"mcpServers":{"12go":{"Enabled":false}}}')
            with self.assertRaises(ValueError):
                migration.migrate(directory)
            self.assertFalse((directory / "provider-state.json").exists())


if __name__ == "__main__":
    unittest.main()
