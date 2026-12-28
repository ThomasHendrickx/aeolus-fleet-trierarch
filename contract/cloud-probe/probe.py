#!/usr/bin/env python3
"""The proof for Claude Code cloud: what the claude program really does.

Runs the real claude program against a real cloud environment and keeps what
it answered, one capture per step, so the stand-in of the contract suite
(contract/support/fake-claude-code-cloud.ts) and the cloud trierarch can be
checked against it. README.md beside this file says what it needs and which
question each step answers.

It uses no fleet and no secret: its first message is a plain sentence, and the
hooks it proves are a project's own, which it commits on a branch of the
repository it is given.
"""

import argparse
import fcntl
import json
import os
import pty
import re
import select
import signal
import struct
import subprocess
import sys
import termios
import threading
import time
from pathlib import Path

# How long the session works before the second message is sent into it.
AT_WORK_WAIT_SECONDS = 15
HOOK_LOG = "$HOME/.aeolus-cloud-probe.jsonl"
HOOK_SCRIPT = ".claude/aeolus-cloud-probe-hook.sh"
# The size of the terminal the start runs in: wide, so the program wraps no line that names the session.
TERMINAL_ROWS, TERMINAL_COLUMNS = 50, 250
# The colours and movements a program writes to a terminal, which are no part of what it said.
TERMINAL_CODES = re.compile(r"\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)")
SESSION_ID = re.compile(r"\b(?:session|cse)_[0-9A-Za-z]+\b")
SESSION_PAGE = re.compile(r"https://claude\.ai/code/(?:session|cse)_[0-9A-Za-z]+")

HOOK = """#!/usr/bin/env bash
# Writes down that a hook ran in this session: when, for which event, and with what Claude Code gave it.
payload="$(cat | tr -d '\\n')"
printf '{"at":"%s","remote":"%s","remoteSessionId":"%s","payload":%s}\\n' \\
  "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "${CLAUDE_CODE_REMOTE:-}" "${CLAUDE_CODE_REMOTE_SESSION_ID:-}" "${payload:-null}" \\
  >> "__LOG__"
"""

SETTINGS = {
    "hooks": {
        event: [{"hooks": [{"type": "command", "command": 'bash "$CLAUDE_PROJECT_DIR/' + HOOK_SCRIPT + '"'}]}]
        for event in ("SessionStart", "UserPromptSubmit", "Stop")
    }
}

READ_BACK = (
    "This is a probe of this cloud session, no task. Run these three commands and answer with their exact "
    "output, each under its command, and nothing else:\n"
    "cat ~/.aeolus-cloud-probe.jsonl\n"
    "git rev-parse --abbrev-ref HEAD\n"
    "printenv CLAUDE_CODE_REMOTE CLAUDE_CODE_REMOTE_SESSION_ID"
)


def fail(why):
    print(f"probe: {why}", file=sys.stderr)
    sys.exit(1)


class Probe:
    def __init__(self, args):
        self.args = args
        self.repository = Path(args.repository).resolve()
        self.started = time.strftime("%Y%m%d-%H%M%S", time.gmtime())
        self.nonce = f"probe-{self.started}"
        self.out = None
        self.steps = []
        self.keeping = threading.Lock()

    def run(self, step, words, cwd=None, stdin="", timeout=None, keeps=True):
        """Runs a program without a terminal, its input on standard input, and keeps what it answered."""
        began = time.monotonic()
        try:
            ran = subprocess.run(words, cwd=cwd, input=stdin, capture_output=True, text=True, timeout=timeout or self.args.timeout)
            capture = {"exit": ran.returncode, "stdout": ran.stdout, "stderr": ran.stderr}
        except subprocess.TimeoutExpired as late:
            capture = {"exit": None, "stdout": late.stdout or "", "stderr": late.stderr or "", "timedOutAfterSeconds": late.timeout}
        capture = {"step": step, "command": words, "stdin": stdin, "seconds": round(time.monotonic() - began, 1), "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), **capture}
        if keeps:
            self.keep(capture)
        return capture

    def run_in_terminal(self, step, words, cwd=None):
        """Runs a program in a terminal of its own, nothing typed into it, and keeps what it wrote there, as plain text."""
        began = time.monotonic()
        controller, terminal = pty.openpty()
        fcntl.ioctl(terminal, termios.TIOCSWINSZ, struct.pack("HHHH", TERMINAL_ROWS, TERMINAL_COLUMNS, 0, 0))
        process = subprocess.Popen(words, cwd=cwd, stdin=terminal, stdout=terminal, stderr=terminal, start_new_session=True, preexec_fn=lambda: fcntl.ioctl(0, termios.TIOCSCTTY, 0))
        os.close(terminal)
        wrote, capture = b"", {}
        until = began + self.args.timeout
        while True:
            if time.monotonic() >= until:
                os.killpg(process.pid, signal.SIGKILL)
                capture = {"timedOutAfterSeconds": self.args.timeout}
                break
            ready, _, _ = select.select([controller], [], [], 1)
            if not ready:
                if process.poll() is not None:
                    break
                continue
            try:
                part = os.read(controller, 65536)
            except OSError:
                # A terminal ends so once the program closed it.
                break
            if not part:
                break
            wrote += part
        process.wait()
        os.close(controller)
        said = TERMINAL_CODES.sub("", wrote.decode(errors="replace")).replace("\r", "")
        capture = {"step": step, "command": words, "stdin": "", "inTerminal": True, "seconds": round(time.monotonic() - began, 1), "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "exit": None if capture else process.returncode, "stdout": said, "stderr": "", **capture}
        self.keep(capture)
        return capture

    def keep(self, capture):
        """Keeps a capture, as a file once the folder of this run is known."""
        with self.keeping:
            self.steps.append(capture)
            if self.out is not None:
                self.out.mkdir(parents=True, exist_ok=True)
                (self.out / f"{len(self.steps):02d}-{capture['step']}.json").write_text(json.dumps(capture, indent=2) + "\n")

    def git(self, *words):
        ran = subprocess.run(["git", "-C", str(self.repository), *words], capture_output=True, text=True)
        if ran.returncode != 0:
            fail(f"git {' '.join(words)} failed: {ran.stderr.strip()}")
        return ran.stdout.strip()

    def claude(self, step, words, stdin="", cwd=None, timeout=None, keeps=True):
        return self.run(step, [self.args.claude, *words], cwd=cwd, stdin=stdin, timeout=timeout, keeps=keeps)

    def preflight(self):
        version = self.claude("version", ["--version"])
        found = re.search(r"\d+\.\d+\.\d+", version["stdout"])
        if version["exit"] != 0 or found is None:
            fail("claude --version answered no version")
        self.out = Path(self.args.out) / found.group(0) / self.started
        steps, self.steps = self.steps, []
        for capture in steps:
            self.keep(capture)
        status = self.claude("auth-status", ["auth", "status", "--json"], keeps=False)
        try:
            login = json.loads(status["stdout"])
        except ValueError:
            login = {}
        if not isinstance(login, dict):
            login = {}
        # Only what the cloud trierarch reads is kept: the answer also names the account.
        kept = {"loggedIn": login.get("loggedIn"), "authMethod": login.get("authMethod")}
        self.keep({**status, "stdout": json.dumps(kept), "stderr": ""})
        if kept != {"loggedIn": True, "authMethod": "claude.ai"}:
            fail(f"the claude program is not signed in to claude.ai ({kept}): sign in with claude, then /login")

    def branch(self):
        """Commits the probe's hooks on a branch of its own and pushes it: a cloud session starts on what GitHub has."""
        origin = self.git("remote", "get-url", "origin")
        if "github.com" not in origin:
            fail(f"the repository's origin is not on github.com: {origin}")
        if self.git("status", "--porcelain") != "":
            fail("the repository has changes that are not committed: give the probe a clean clone")
        if (self.repository / ".claude" / "settings.json").exists():
            fail("the repository has a .claude/settings.json already: give the probe a repository of its own")
        if not self.args.push:
            fail(f"the probe commits its hooks on a new branch and pushes it to {origin}: run it again with --push to allow that")
        name = f"aeolus-cloud-probe-{self.started}"
        self.git("checkout", "-q", "-b", name)
        (self.repository / ".claude").mkdir(exist_ok=True)
        (self.repository / HOOK_SCRIPT).write_text(HOOK.replace("__LOG__", HOOK_LOG))
        (self.repository / ".claude" / "settings.json").write_text(json.dumps(SETTINGS, indent=2) + "\n")
        self.git("add", ".claude")
        self.git("commit", "-q", "-m", "The hooks of the Claude Code cloud probe")
        self.git("push", "-q", "-u", "origin", name)
        return name

    def start(self):
        """The start, in a terminal of its own with the first message as its last word: the program starts no session without one."""
        words = []
        if self.args.environment:
            words += ["--settings", json.dumps({"remote": {"defaultEnvironmentId": self.args.environment}})]
        if self.args.model:
            words += ["--model", self.args.model]
        first = f"This is a probe of this cloud session, no task. Its word is {self.nonce}. Answer with the single word ready."
        return self.run_in_terminal("start", [self.args.claude, *words, "--cloud", first], cwd=str(self.repository))

    def send(self, step, session, text, timeout=None):
        return self.claude(step, ["-p", "--cloud", session, "--output-format", "json"], stdin=text, timeout=timeout)

    def while_at_work(self, session):
        """A message sent while the session works: both are kept with when each was sent and answered."""
        slow = threading.Thread(target=self.send, args=("at-work-first", session, "This is a probe, no task. Run `sleep 90`, then answer with the single word first-done."))
        slow.start()
        time.sleep(AT_WORK_WAIT_SECONDS)
        self.send("at-work-second", session, "This is a probe, no task. Answer with the single word second-done.")
        slow.join()

    def answers(self, branch, start, session):
        """What the captures say for each question of the design, and what a person still has to look at."""
        named = SESSION_ID.search(start["stdout"] + start["stderr"])
        read_back = next((step for step in self.steps if step["step"] == "read-back"), None)
        said = (read_back or {}).get("stdout", "")
        answers = {
            "1 start in a terminal of its own, the first message its last word": f"exit {start['exit']} after {start['seconds']} s: see the start capture",
            "2 the start answers the session's id": named.group(0) if named else "no id in what it wrote",
            "3 CLAUDE_CODE_REMOTE_SESSION_ID is the id -p --cloud takes": "compare the read-back's printenv with the session " + (session or "(none)"),
            "4 hooks run on the first message and on a -p --cloud message, with its text": "the read-back's hook lines: one UserPromptSubmit with the first message, one with the read-back's own text" if said else "no read-back",
            "5 the model can be picked": f"started with --model {self.args.model}: see the start capture and the SessionStart line" if self.args.model else "not asked: run again with --model",
            "6 the session starts on the branch of the folder": f"the read-back's branch should be {branch}",
            "7 the start can name the cloud environment": f"started with {self.args.environment} in its settings: see the start capture" if self.args.environment else "not asked: run again with --environment",
            "8 after a pause and after a replaced VM": "by hand: run again later with --session, and compare the hook lines and the word the session remembers",
            "9 a message sent while the session works": "compare when at-work-second was answered with at-work-first, and the order of the hook lines in the last read-back",
            "10 how long a start takes until the first hook": "the first hook line's time minus the start capture's time",
            "11 a session started this way stops to ask for a permission": "it does not when the read-back holds the commands' output",
            "12 the account's connectors reach the session": "the connectors capture; run again in an environment with ENABLE_CLAUDEAI_MCP_SERVERS=false and compare",
        }
        (self.out / "answers.json").write_text(json.dumps(answers, indent=2) + "\n")
        for question, answer in answers.items():
            print(f"{question}: {answer}")
        print(f"\nThe captures are in {self.out}. Check them for personal data before they are committed.")

    def main(self):
        self.preflight()
        session, branch, start = self.args.session, None, {"exit": None, "seconds": None, "stdout": "", "stderr": ""}
        if session is None:
            branch = self.branch()
            start = self.start()
            page = SESSION_PAGE.search(start["stdout"] + start["stderr"])
            named = SESSION_ID.search(start["stdout"] + start["stderr"])
            if start["exit"] != 0:
                self.answers(branch, start, None)
                fail("the start failed: see its capture")
            if named is None:
                self.answers(branch, start, None)
                fail("the start named no session: find its id on claude.ai/code and run again with --session <id>")
            session = named.group(0)
            print(f"session {session}" + (f", {page.group(0)}" if page else ""))
        self.send("read-back", session, READ_BACK)
        if not self.args.session:
            self.while_at_work(session)
            self.send("read-back-after-work", session, READ_BACK)
            self.send("connectors", session, "This is a probe, no task. List the names of the MCP servers you have tools of, one per line, or answer none.")
        else:
            self.send("remembers", session, "This is a probe, no task. Answer with the word the first message of this session gave you, or unknown.")
        self.answers(branch, start, session)


def arguments():
    parser = argparse.ArgumentParser(description="Probe what the claude program does on Claude Code cloud, and keep its answers as captures.")
    parser.add_argument("--repository", required=True, help="a clean clone of a GitHub repository of the probe's own, which the cloud environment may read")
    parser.add_argument("--push", action="store_true", help="allow the probe to push its branch with its hooks to the repository's origin")
    parser.add_argument("--environment", help="the id of the cloud environment to start in (env_...), named in the start's settings; the login's default one without")
    parser.add_argument("--model", help="a model to start the session with")
    parser.add_argument("--session", help="go on in this session instead of starting one: after a pause, or after its VM was replaced")
    parser.add_argument("--claude", default="claude", help="the claude program")
    parser.add_argument("--timeout", type=int, default=900, help="how many seconds one run of the claude program may take")
    parser.add_argument("--out", default=str(Path(__file__).resolve().parent.parent / "fixtures" / "claude-code-cloud"), help="where the captures go")
    return parser.parse_args()


if __name__ == "__main__":
    os.environ.setdefault("PYTHONDONTWRITEBYTECODE", "1")
    Probe(arguments()).main()
