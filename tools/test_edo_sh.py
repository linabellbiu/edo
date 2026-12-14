import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest


class EDOScriptTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name) / "EDO test"
        self.root.mkdir()
        shutil.copy(Path(__file__).resolve().parents[1] / "edo.sh", self.root)
        runner = self.root / "edo-compose"
        runner.write_text('#!/bin/sh\nprintf "%s\\n" "$*"\n')
        runner.chmod(0o755)
        self.env = {"PATH": os.environ["PATH"]}

    def run_script(self, *args, success=True):
        result = subprocess.run(["sh", str(self.root / "edo.sh"), *args], cwd=self.root.parent,
                                env=self.env, text=True, capture_output=True)
        self.assertEqual(result.returncode == 0, success, result.stderr)
        return result.stdout.splitlines()

    def source_tree(self):
        (self.root / "Dockerfile").touch()
        (self.root / "deploy").mkdir()
        (self.root / "deploy/compose.build.yml").touch()

    def test_standalone_from_source(self):
        self.source_tree()
        cmd = "-f docker-compose.yml -f deploy/compose.build.yml "
        self.assertEqual(self.run_script("build"), [cmd + "build api web"])
        self.assertEqual(self.run_script("start"),
                         [cmd + "check", cmd + "build api web", cmd + "up -d --no-build --wait"])
        self.assertEqual(self.run_script("restart"),
                         [cmd + "check", cmd + "stop api web", cmd + "up -d --no-build --wait"])
        self.assertEqual(self.run_script("stop"), [cmd + "stop"])

    def test_standalone_from_package(self):
        cmd = "-f docker-compose.yml "
        self.assertEqual(self.run_script("start"), [cmd + "check", cmd + "up -d --no-build --wait"])
        self.assertEqual(self.run_script("build"), [cmd + "pull api web"])
        self.assertEqual(self.run_script("status"), [cmd + "ps -a"])
        self.assertEqual(self.run_script("logs"), [cmd + "logs --tail=100 -f api web"])
        self.assertEqual(self.run_script("check"), [cmd + "check"])
        self.assertIn("./edo.sh start", "\n".join(self.run_script("--help")))

    def test_standalone_keeps_overrides_separate_from_split_roles(self):
        (self.root / "docker-compose.override.yml").touch()
        cmd = "-f docker-compose.yml -f docker-compose.override.yml "
        self.assertEqual(self.run_script("start"), [cmd + "check", cmd + "up -d --no-build --wait"])
        self.assertEqual(self.run_script("control", "check"),
                         ["-f docker-compose.yml -f docker-compose.control.yml check"])
        self.source_tree()
        self.assertEqual(self.run_script("check"),
                         ["-f docker-compose.yml -f deploy/compose.build.yml -f docker-compose.override.yml check"])

    def test_restart_aborts_before_stop_on_failed_check(self):
        (self.root / "edo-compose").write_text('#!/bin/sh\nprintf "%s\\n" "$*"\nexit 1\n')
        self.assertEqual(self.run_script("restart", success=False), ["-f docker-compose.yml check"])

    def test_control_from_source(self):
        self.source_tree()
        cmd = "-f docker-compose.yml -f docker-compose.control.yml -f deploy/compose.build.yml "
        self.assertEqual(self.run_script("control", "build"), [cmd + "build api web"])
        self.assertEqual(self.run_script("control", "start"),
                         [cmd + "check", cmd + "build api web", cmd + "up -d --no-build --wait"])
        self.assertEqual(self.run_script("control", "restart"),
                         [cmd + "check", cmd + "stop api web", cmd + "up -d --no-build --wait"])
        self.assertEqual(self.run_script("control", "stop"), [cmd + "stop"])

    def test_agent_does_not_require_credentials_to_build_or_stop(self):
        self.source_tree()
        cmd = "-p edo-agent -f docker-compose.agent.yml -f deploy/compose.agent-build.yml "
        self.assertEqual(self.run_script("agent", "build"), [cmd + "build agent"])
        self.assertEqual(self.run_script("agent", "stop"), [cmd + "stop"])
        self.assertFalse(self.run_script("agent", "start", success=False))
        (self.root / "edo-agent-token").write_text("test.registration")
        (self.root / ".env.agent").write_text("EDO_AGENT_URL=https://control.example.org")
        (self.root / "edo-agent-git").mkdir()
        cmd = "--env-file .env.agent " + cmd + "-f deploy/compose.agent-git.yml "
        self.assertEqual(self.run_script("agent", "start"),
                         [cmd + "check", cmd + "build agent", cmd + "up -d --no-build --wait"])
        self.assertEqual(self.run_script("agent", "restart"),
                         [cmd + "check", cmd + "stop agent", cmd + "up -d --no-build --wait"])

    def test_release_and_argument_validation(self):
        cmd = "-f docker-compose.yml -f docker-compose.control.yml "
        self.assertEqual(self.run_script("control", "build"), [cmd + "pull api web"])
        self.assertEqual(self.run_script("control", "start"), [cmd + "check", cmd + "up -d --no-build --wait"])
        for args in (("down",), ("stop", "-v"), ("control",), ("agent",),
                     ("control", "down"), ("other", "stop"), ("agent", "stop", "-v")):
            self.assertFalse(self.run_script(*args, success=False))


if __name__ == "__main__":
    unittest.main()
