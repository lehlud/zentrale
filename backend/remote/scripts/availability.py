"""List occupants, excluding verified SSH sessions that only carry transport."""

import json
from pathlib import Path
import re
import subprocess
import sys


SSH_TRANSPORT = {"sshd", "sshd-session", "sshd-auth"}


def command(*args):
    return subprocess.check_output(args, text=True, timeout=1.5, stderr=subprocess.DEVNULL)


def sessions_only_transport(logins, user, run, cgroups, proc):
    sessions = [
        session for session in logins
        if session["user"] == user and session["class"] != "manager"
    ]
    return bool(sessions) and all(transport_session(session, run, cgroups, proc) for session in sessions)


def transport_session(session, run, cgroups, proc):
    identifier = session["session"]
    uid = session["uid"]
    if not re.fullmatch(r"[a-zA-Z0-9]+", identifier) or not isinstance(uid, int) or uid < 0:
        return False
    scope = f"session-{identifier}.scope"
    properties = dict(
        line.split("=", 1)
        for line in run(
            "loginctl", "show-session", "--all", "--no-pager",
            "-p", "Name", "-p", "User", "-p", "Remote", "-p", "Service",
            "-p", "Class", "-p", "TTY", "-p", "Display", "-p", "Seat", "-p", "Scope",
            identifier,
        ).splitlines()
    )
    expected = {
        "Name": session["user"], "User": str(uid), "Remote": "yes", "Service": "sshd",
        "Class": "user", "TTY": "", "Display": "", "Seat": "", "Scope": scope,
    }
    if any(properties.get(key) != value for key, value in expected.items()):
        return False

    directory = cgroups / "user.slice" / f"user-{uid}.slice" / scope
    statistics = dict(line.split() for line in (directory / "cgroup.stat").read_text().splitlines())
    if statistics.get("nr_descendants") != "0":
        return False
    processes = directory / "cgroup.procs"
    pids = set(processes.read_text().split())
    return (
        bool(pids)
        and all(pid.isdecimal() and (proc / pid / "comm").read_text().strip() in SSH_TRANSPORT for pid in pids)
        and pids == set(processes.read_text().split())
    )


def occupants(who, own_user, run=command, cgroups=Path("/sys/fs/cgroup"), proc=Path("/proc")):
    users = {}
    for line in who.splitlines():
        fields = line.split()
        if fields and fields[0] != own_user:
            users.setdefault(fields[0], set()).add(fields[1] if len(fields) > 1 else "")

    headless = {user for user, terminals in users.items() if terminals == {"sshd"}}
    if not headless:
        return sorted(users)
    try:
        logins = json.loads(run("loginctl", "list-sessions", "--json=short", "--no-pager"))
    except (OSError, ValueError, subprocess.SubprocessError):
        return sorted(users)

    for user in headless:
        try:
            if sessions_only_transport(logins, user, run, cgroups, proc):
                del users[user]
        except (OSError, ValueError, TypeError, KeyError, subprocess.SubprocessError):
            continue
    return sorted(users)


if __name__ == "__main__":
    print("\nZENTRALE_OCCUPANCY:" + " ".join(occupants(command("who"), sys.argv[1])))
