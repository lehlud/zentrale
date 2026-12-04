import json
from pathlib import Path
import tempfile
import unittest

from availability import occupants


class AvailabilityTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.cgroups = Path(temporary.name) / "cgroup"
        self.proc = Path(temporary.name) / "proc"
        self.scope = self.cgroups / "user.slice/user-72408.slice/session-1351.scope"
        self.scope.mkdir(parents=True)
        (self.scope / "cgroup.stat").write_text("nr_descendants 0\n")
        (self.scope / "cgroup.procs").write_text("101\n102\n")
        self.add_process(101, "sshd-session")
        self.add_process(102, "sshd-session")
        self.sessions = [
            {"user": "other", "class": "user", "session": "1351", "uid": 72408},
            {"user": "other", "class": "manager", "session": "1352", "uid": 72408},
        ]
        self.properties = (
            "Name=other\nUser=72408\nRemote=yes\nService=sshd\nClass=user\n"
            "TTY=\nDisplay=\nSeat=\nScope=session-1351.scope\n"
        )

    def add_process(self, pid, name):
        directory = self.proc / str(pid)
        directory.mkdir(parents=True)
        (directory / "comm").write_text(name + "\n")

    def probe(self, who="developer pts/0\nother sshd\n"):
        def run(*command):
            if command[:2] == ("loginctl", "list-sessions"):
                return json.dumps(self.sessions)
            self.assertEqual(command[:2], ("loginctl", "show-session"))
            self.assertEqual(command[-1], "1351")
            self.assertCountEqual(
                [command[i + 1] for i, flag in enumerate(command) if flag == "-p"],
                ["Name", "User", "Remote", "Service", "Class", "TTY", "Display", "Seat", "Scope"],
            )
            return self.properties

        return occupants(who, "developer", run, self.cgroups, self.proc)

    def test_pure_ssh_transport_does_not_count(self):
        self.assertEqual(self.probe(), [])

    def test_remote_work_counts_even_without_tty(self):
        self.add_process(103, "python3")
        (self.scope / "cgroup.procs").write_text("101\n102\n103\n")
        self.assertEqual(self.probe(), ["other"])

    def test_interactive_login_counts(self):
        self.assertEqual(self.probe("other sshd\nother pts/2\n"), ["other"])

    def test_unverified_session_counts(self):
        (self.scope / "cgroup.stat").unlink()
        self.assertEqual(self.probe(), ["other"])
        self.sessions.clear()
        self.assertEqual(self.probe(), ["other"])
