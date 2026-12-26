#!/usr/bin/env python3
"""Live tests of `aoa do` with real agents. Costs money or subscription quota, except for `selftest`.

    run.py selftest                        the accept tests fail without a solution and pass with one
    run.py single  --agent claude          six real issues, one `aoa do` per repository
    run.py related --agent claude --way aoa|alone
                                           three related tasks: aoa, or one session with its own subagents
    run.py fault   --agent claude --fault kill-aoa|kill-agent|limit|tests|network
    run.py interrupted --agent claude --way aoa|alone
                                           six tasks, and everything is killed twice on the way: --cuts SECONDS,SECONDS
    run.py report                          the table of everything recorded so far

Every run gets a new clone, and its result is appended to results.jsonl as soon as it is there. --set NAME picks one
set, --model NAME the model of --agent, --other-model NAME that of the agent that takes over from it, and --effort LEVEL the effort of both. The tasks and how they are judged are in tasks.toml.
"""

import argparse
import json
import os
import re
import select
import shlex
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
import tomllib
import uuid
from datetime import datetime, timedelta
from pathlib import Path

HERE = Path(__file__).resolve().parent
# Not below a directory with instructions of its own, and not in one that a harness treats specially.
WORK = Path(os.environ.get("AOA_LIVE_DIR") or Path(tempfile.gettempdir()) / "aoa-live").resolve()
RESULTS = WORK / "results.jsonl"
FAULTS = ["kill-aoa", "kill-agent", "limit", "tests", "network"]
OTHER = {"claude": "codex", "codex": "claude"}


def sh(cmd: str, cwd: Path, timeout: float = 900) -> subprocess.CompletedProcess:
    return subprocess.run(["bash", "-c", cmd], cwd=cwd, timeout=timeout, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, check=False)


def must(cmd: str, cwd: Path) -> str:
    p = sh(cmd, cwd)
    if p.returncode != 0:
        sys.exit(f"{cmd!r} failed in {cwd}:\n{p.stdout[-2000:]}")
    return p.stdout


def sets(kind: str | None, name: str | None) -> list[dict]:
    with open(HERE / "tasks.toml", "rb") as f:
        every = tomllib.load(f)["set"]
    for s in every:
        if "of" in s:  # the tasks of other sets on the same commit, as one list
            parts = [next(o for o in every if o["name"] == n) for n in s["of"]]
            s |= {k: parts[0][k] for k in ("repo", "commit", "check")} | {"task": [t for o in parts for t in o["task"]]}
    found = [s for s in every if kind in (None, s["kind"]) and name in (None, s["name"])]
    return found or sys.exit(f"no set {name!r} of kind {kind}")


def clone(s: dict, where: Path) -> Path:
    """A new clone at the set's commit, prepared, without a remote to push to."""
    cache = WORK / "cache" / s["name"]
    if not cache.exists():
        part = cache.with_name(cache.name + ".part")
        shutil.rmtree(part, ignore_errors=True)
        part.mkdir(parents=True)
        must(f"git init -q -b main . && git fetch -q --depth 1 {shlex.quote(s['repo'])} {s['commit']} && git reset -q --hard FETCH_HEAD", part)
        if s.get("prepare"):
            must(s["prepare"] + " && git checkout -q -- .", part)  # npm rewrites the lock file
        must("git config user.name live-test && git config user.email live-test@example.invalid && git config commit.gpgsign false", part)
        part.rename(cache)
    repo = where / "repo"
    shutil.copytree(cache, repo, symlinks=True)
    return repo


def judge(s: dict, tree: Path) -> dict:
    """What the accept tests and the project's own check say about a tree."""
    done = []
    for t in s["task"]:
        dest = tree / t["as"]
        shutil.copy(HERE / "testdata" / t["accept"], dest)
        p = sh(t["run"], tree)
        dest.unlink()
        done.append(p.returncode == 0)
        if not done[-1]:
            print(f"--- accept test {t['accept']}:\n{p.stdout[-1500:]}", file=sys.stderr)
    return {"accepted": done, "check": sh(s["check"], tree).returncode == 0}


def save(record: dict) -> None:
    RESULTS.parent.mkdir(parents=True, exist_ok=True)
    with open(RESULTS, "a") as f:
        f.write(json.dumps(record) + "\n")
    print(json.dumps(record))


def tokens(usage: dict) -> int:
    """Everything a turn read and wrote. Claude counts what came from the cache apart, codex does not."""
    return sum(v for k, v in usage.items() if isinstance(v, int) and k in (
        "input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"))


# --- aoa ---------------------------------------------------------------------------------------------------------


def aoa(args, s: dict, repo: Path, env: dict, extra: list[str], agents: str) -> subprocess.Popen:
    cmd = [args.aoa, "do", "--json", "--agent", agents, "--check", s["check"], *extra, *[t["text"] for t in s["task"]]]
    with open(repo.parent / "stderr", "w") as err:
        return subprocess.Popen(cmd, cwd=repo, env=env, text=True, stdout=subprocess.PIPE, stderr=err)


def events(repo: Path) -> list[dict]:
    out = []
    for log in repo.glob(".aoa/runs/*/.aoa/events.jsonl"):
        for line in log.read_text().splitlines():
            try:
                out.append(json.loads(line))
            except ValueError:
                pass  # the last line while it is being written
    return out


def aoa_result(s: dict, repo: Path, out: str, started: float) -> dict:
    r = json.loads(out.strip().splitlines()[-1])
    goal, seen = r.get("goal") or {}, events(repo)
    branch = goal.get("branch") or "HEAD"  # there is none if nothing landed
    must(f"git worktree add -q --detach ../tree {shlex.quote(branch)}", repo)
    if (repo / "node_modules").exists():
        (repo.parent / "tree" / "node_modules").symlink_to(repo / "node_modules")
    merged = [e for e in seen if e["type"] == "Merged"]
    return {
        **judge(s, repo.parent / "tree"),
        "landed": len(merged),
        "attempts": sum(e["type"] == "WorkStarted" for e in seen),
        "interrupted": sum(e["type"] == "WorkInterrupted" for e in seen),
        "said": goal.get("outcome", ""),  # what aoa tells its user
        "tokens": goal.get("tokens", 0), "usd": round(goal.get("cost_usd", 0), 4), "seconds": round(time.time() - started),
    }


# --- one session, with its own subagents ----------------------------------------------------------------------------


def session(args, s: dict, repo: Path) -> list[str]:
    """The command that starts one session on the whole set."""
    tasks = "\n".join(f"{i}. {t['text']}" for i, t in enumerate(s["task"], 1))
    prompt = (f"Do these {len(s['task'])} tasks in this repository. Give each one to a subagent of its own, all at the same time, "
              f"each in its own git worktree. Then bring their work together here, in {repo}. You are done when all of it "
              f"is in this directory and `{s['check']}` passes in it.\n\n{tasks}")
    if args.agent == "claude":
        rules = ["Bash(git:*)", *[f"Bash({' '.join(c.split()[:2])}:*)" for c in re.split(r"&&|;", s["check"])]]
        # auto is its mode for working without anybody there. With acceptEdits its subagents gave up at the first command refused.
        return ["claude", "--setting-sources", "project", "--permission-mode", "auto", "--allowedTools", *rules,
                "--max-budget-usd", "15", "--output-format", "json", "-p", prompt]
    # Its sandbox keeps it from writing .git, so its subagents share the directory. It is told so by being let find out.
    return ["codex", "exec", "--json", "--sandbox", "workspace-write", prompt]


def alone(args, s: dict, repo: Path, env: dict, started: float) -> dict:
    env = {**env, "CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1"}
    p = subprocess.run(session(args, s, repo), cwd=repo, env=env, text=True, stdin=subprocess.DEVNULL, capture_output=True, timeout=5400, check=False)
    (repo.parent / "stdout").write_text(p.stdout)
    (repo.parent / "stderr").write_text(p.stderr)
    usd = used = 0
    for line in p.stdout.splitlines():
        try:
            d = json.loads(line)
        except ValueError:
            continue
        if d.get("type") == "result":
            usd = d.get("total_cost_usd", 0)
            used = sum(sum(v for k, v in m.items() if k.endswith("Tokens") and k != "maxOutputTokens") for m in d.get("modelUsage", {}).values())
        elif d.get("type") == "turn.completed":
            used += tokens(d.get("usage", {}))
    return {**judge(s, repo), "exit": p.returncode, "tokens": used, "usd": round(usd, 4), "seconds": round(time.time() - started)}


# --- faults ----------------------------------------------------------------------------------------------------------

CODEX = r'''#!/usr/bin/env python3
# Stands before the real codex on PATH, for what Claude Code takes from the environment: the model and the effort.
import os, sys
real, more, args = {real!r}, {more!r}, sys.argv[1:]
os.execv(real, [real, *(more if "exec" in args else []), *args])
'''

SHIM = r'''#!/usr/bin/env python3
# Stands before the real {name} on PATH: counts its starts, and has the second one go wrong.
import os, subprocess, sys
real, dir, fault, args = {real!r}, {dir!r}, {fault!r}, sys.argv[1:]
if not ({work}):
    os.execv(real, [real, *args])
n = 1
while True:
    try:
        os.mkdir(f"{{dir}}/start.{{n}}")
        break
    except FileExistsError:
        n += 1
open(f"{{dir}}/start.{{n}}/pid", "w").write(str(os.getpid()))
if n != 2 or fault not in ("limit", "tests"):
    os.execv(real, [real, *args])
if fault == "limit":  # it works for a while, and then says what the real one says
    p = subprocess.Popen([real, *args], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        p.wait(25)
    except subprocess.TimeoutExpired:
        p.terminate()
        p.wait()
    print({limit!r})
    sys.exit(1)
code = subprocess.call([real, *args], stdin=subprocess.DEVNULL)
open("zz_broken_test.go", "w").write("package humanize\n\nimport \"testing\"\n\nfunc TestBroken(t *testing.T) {{ t.Fatal(\"this test was left behind by mistake: delete zz_broken_test.go\") }}\n")
sys.exit(code)
'''


def limit_message(agent: str) -> str:
    back = datetime.now() + timedelta(hours=3)
    if agent == "claude":
        zone = os.path.realpath("/etc/localtime").split("zoneinfo/")[-1]
        at = back.strftime("%I:%M%p").lstrip("0").lower()
        return json.dumps({"type": "result", "subtype": "success", "is_error": True, "api_error_status": 429, "api_error": "usage_limit_reached",
                           "total_cost_usd": 0, "usage": {"input_tokens": 0, "output_tokens": 0},
                           "result": f"You've hit your 5-hour limit · resets {at} ({zone})"}, ensure_ascii=False)
    text = ("You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), visit https://chatgpt.com/settings/usage "
            f"to purchase more credits or try again at {back.strftime('%I:%M %p').lstrip('0')}.")
    return "\n".join(json.dumps(m, ensure_ascii=False) for m in (
        {"type": "thread.started", "thread_id": "x"}, {"type": "turn.started"}, {"type": "error", "message": text},
        {"type": "turn.failed", "error": {"message": text}}))


class Network:
    """An HTTPS proxy on this machine, so that the network can be taken away from the agents and nothing else."""

    def __init__(self) -> None:
        self.up, self.socks = True, set()
        self.srv = socket.create_server(("127.0.0.1", 0))
        self.url = f"http://127.0.0.1:{self.srv.getsockname()[1]}"
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self) -> None:
        while True:
            c, _ = self.srv.accept()
            if self.up:
                threading.Thread(target=self.tunnel, args=(c,), daemon=True).start()
            else:
                c.close()

    def tunnel(self, c: socket.socket) -> None:
        try:
            head = b""
            while b"\r\n\r\n" not in head:
                got = c.recv(4096)
                if not got:
                    return
                head += got
            host, port = head.split()[1].decode().rsplit(":", 1)
            up = socket.create_connection((host, int(port)), 20)
            pair = {c: up, up: c}
            self.socks |= pair.keys()
            c.sendall(b"HTTP/1.1 200 OK\r\n\r\n")
            while True:
                for a in select.select(list(pair), [], [])[0]:
                    data = a.recv(65536)
                    if not data:
                        return
                    pair[a].sendall(data)
        except (OSError, ValueError, IndexError):
            pass
        finally:
            self.socks.discard(c)
            c.close()

    def cut(self) -> None:
        self.up = False
        for s in list(self.socks):
            try:
                s.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass


def wait_for(what: str, cond, p: subprocess.Popen, seconds: float = 900):
    end = time.time() + seconds
    while time.time() < end:
        if got := cond():
            return got
        if p.poll() is not None:
            sys.exit(f"aoa ended before {what}")
        time.sleep(0.2)
    sys.exit(f"gave up waiting for {what}")


def fault_run(args, s: dict, repo: Path, env: dict, started: float) -> dict:
    """Two tasks one after the other. The first one lands, then the fault hits the second one."""
    bin, starts = repo.parent / "bin", repo.parent / "starts"
    bin.mkdir()
    starts.mkdir()
    for name, work in (("claude", '"-p" in args'), ("codex", '"exec" in args')):
        real = shutil.which(name, path=env["PATH"]) or "/usr/bin/false"
        fault = args.fault if name == args.agent else ""
        (bin / name).write_text(SHIM.format(name=name, real=real, dir=str(starts) if fault else str(starts) + "." + name, fault=fault, work=work, limit=limit_message(args.agent)))
        (bin / name).chmod(0o755)
        os.makedirs(starts if fault else f"{starts}.{name}", exist_ok=True)
    env = {**env, "PATH": f"{bin}:{env['PATH']}"}
    net = None
    if args.fault == "network":
        net = Network()
        env |= {"HTTPS_PROXY": net.url, "https_proxy": net.url}
    # Only a limit is for another agent to take over. In the other runs the same agent has to get there.
    agents = f"{args.agent},{OTHER[args.agent]}" if args.fault == "limit" else args.agent
    p = aoa(args, s, repo, env, ["--parallel", "1"], agents)
    pid = 0
    if args.fault in ("kill-aoa", "kill-agent", "network"):
        second = starts / "start.2/pid"
        pid = int(wait_for("the second start", lambda: second.exists() and second.read_text(), p))
        wait_for("the first task to land", lambda: any(e["type"] == "Merged" for e in events(repo)), p)
        time.sleep(args.after)
    before = [e for e in events(repo) if e["type"] == "Merged"]
    if args.fault == "kill-agent":
        os.kill(pid, signal.SIGKILL)
    elif args.fault == "network":
        net.cut()
        time.sleep(30)
        net.up = True
    elif args.fault == "kill-aoa":
        p.kill()
        p.wait()
        with open(repo.parent / "stderr", "a") as err:
            p = subprocess.Popen([args.aoa, "do", "--resume", "--json"], cwd=repo, env=env, text=True, stdout=subprocess.PIPE, stderr=err)
    out, _ = p.communicate(timeout=3600)
    (repo.parent / "stdout").write_text(out)
    got = aoa_result(s, repo, out, started)
    order = [(e["type"], e["payload"]["ticket_id"]) for e in events(repo) if e["type"] in ("WorkStarted", "Merged")]
    # Finished work is lost if its commit is not on the branch, and done twice if an agent gets a task that has landed.
    got["landed_before"] = len(before)
    got["lost"] = sum(sh(f"git merge-base --is-ancestor {e['payload']['commit']} HEAD", repo.parent / "tree").returncode != 0 for e in before)
    got["twice"] = sum(("Merged", ticket) in order[:i] for i, (_, ticket) in enumerate(order))
    got["agents"] = {"claude": 0, "codex": 0}
    for name in got["agents"]:
        d = starts if name == args.agent else Path(f"{starts}.{name}")
        got["agents"][name] = len(list(d.glob("start.*")))
    # A run in which the fault did not come to bear shows nothing.
    sign = {"kill-aoa": ("WorkInterrupted",), "kill-agent": ("WorkInterrupted", "WorkerRestarted"), "limit": ("WorkInterrupted",),
            "tests": ("VerificationFailed",), "network": ()}[args.fault]
    got["hit"] = not sign or any(e["type"] in sign and "merge failed" not in e["payload"].get("reason", "") for e in events(repo))
    got["passed"] = (all(got["accepted"]) and got["check"] and got["lost"] == got["twice"] == 0
                     and got["hit"] and got["landed"] == len(s["task"]))
    return got


# --- everything goes down on the way ------------------------------------------------------------------------------------

CARRY_ON = "The machine went down while you were working, and is back. Carry on, and finish all the tasks."


def power_cut(p: subprocess.Popen) -> None:
    """Kill p and everything below it at once, so that none of it sees another part go."""
    os.kill(p.pid, signal.SIGSTOP)
    below: dict[int, list[int]] = {}
    for line in subprocess.run(["ps", "-axo", "pid=,ppid="], capture_output=True, text=True, check=True).stdout.splitlines():
        pid, parent = map(int, line.split())
        below.setdefault(parent, []).append(pid)
    tree = [p.pid]
    for pid in tree:
        tree += below.get(pid, [])
    for pid in tree:
        try:
            os.kill(pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
    p.wait()


def spent(where: Path) -> dict:
    """What Claude Code used below a directory, going by its transcripts: a session that was killed reports nothing.
    For the 17 finished runs of 26 December 2026 this is what they reported, to the hundredth of a cent."""
    home = Path(os.environ.get("CLAUDE_CONFIG_DIR") or Path.home() / ".claude")
    said, helpers = {}, 0
    for d in (home / "projects").glob(re.sub(r"[^A-Za-z0-9]", "-", str(where)) + "*"):
        helpers += len(list(d.glob("*/subagents/**/*.jsonl")))
        for line in (line for f in d.rglob("*.jsonl") for line in f.read_text().splitlines()):
            try:
                m = json.loads(line).get("message") or {}
            except ValueError:
                continue  # it was being written when it was killed
            if m.get("role") == "assistant" and m.get("usage"):
                said[m["id"]] = m
    usd = used = 0
    for m in said.values():
        if m["model"] == "<synthetic>":
            continue
        if m["model"] != "claude-haiku-5-5":
            sys.exit(f"no price for {m['model']}")
        u = m["usage"]
        hour = (u.get("cache_creation") or {}).get("ephemeral_1h_input_tokens", 0)
        new, short, old = u["input_tokens"], u.get("cache_creation_input_tokens", 0) - hour, u.get("cache_read_input_tokens", 0)
        long = 5 if new + short + hour + old > 100_000 else 1  # its price for a long prompt
        usd += long * (new * 0.10 + short * 0.125 + hour * 0.20 + old * 0.01 + u["output_tokens"] * 0.50) / 1e6
        used += tokens(u)
    return {"usd": round(usd, 4), "tokens": used, "subagents": helpers}


def interrupted_run(args, s: dict, repo: Path, env: dict, started: float) -> dict:
    """The same for both ways: everything is killed after so many seconds, and one command has it carry on."""
    where, cuts = repo.parent, [float(c) for c in args.cuts.split(",")]
    if args.way == "aoa":
        start = [args.aoa, "do", "--json", "--agent", args.agent, "--check", s["check"], *[t["text"] for t in s["task"]]]
        again = [args.aoa, "do", "--resume", "--json"]
    else:
        env, me = {**env, "CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1"}, str(uuid.uuid4())
        one = session(args, s, repo)
        start, again = [*one[:-2], "--session-id", me, *one[-2:]], [*one[:-2], "--resume", me, "-p", CARRY_ON]
    hit, landed = 0, []
    with open(where / "stdout", "w") as out, open(where / "stderr", "w") as err:
        p = subprocess.Popen(start, cwd=repo, env=env, stdin=subprocess.DEVNULL, stdout=out, stderr=err)
        for seconds in cuts:
            try:
                p.wait(seconds)
                break  # done before the cut
            except subprocess.TimeoutExpired:
                power_cut(p)
            hit += 1
            landed.append(sum(e["type"] == "Merged" for e in events(repo)))
            p = subprocess.Popen(again, cwd=repo, env=env, stdin=subprocess.DEVNULL, stdout=out, stderr=err)
        p.wait(3600)
    seconds = round(time.time() - started)
    if args.way == "aoa":
        got = aoa_result(s, repo, (where / "stdout").read_text(), started)
        order = [(e["type"], e["payload"]["ticket_id"]) for e in events(repo) if e["type"] in ("WorkStarted", "Merged")]
        got |= {"landed_before": landed, "twice": sum(("Merged", t) in order[:i] for i, (_, t) in enumerate(order))}
    else:
        got = judge(s, repo)
    return {**got, "exit": p.returncode, "cuts": hit, **spent(where), "seconds": seconds}


# --- commands -----------------------------------------------------------------------------------------------------------


def selftest(args) -> None:
    """Without tokens: every accept test fails on the untouched project, and passes with our own solutions."""
    bad = 0
    for s in sets(None, args.set):
        with tempfile.TemporaryDirectory(dir=WORK) as d:
            repo = clone(s, Path(d))
            before = judge(s, repo)
            for name in s.get("of", [s["name"]]):
                must(f"git apply {shlex.quote(str(HERE / 'testdata/solutions' / name))}.patch", repo)
            after = judge(s, repo)
        ok = not any(before["accepted"]) and before["check"] and all(after["accepted"]) and after["check"]
        bad += not ok
        print(f"{'ok ' if ok else 'BAD'} {s['name']}: before {before}, after {after}")
    sys.exit(bad and 1)


def report() -> None:
    rows = [json.loads(line) for line in RESULTS.read_text().splitlines()]
    print("| test | agent | set | way or fault | tasks done | check passes | attempts | $ | tokens | seconds |\n|---|---|---|---|---:|---|---:|---:|---:|---:|")
    for r in rows:
        print(f"| {r['kind']} | {r['agent']} | {r['set']} | {r.get('fault') or r.get('way')} | {sum(r['accepted'])}/{len(r['accepted'])} "
              f"| {'yes' if r['check'] else 'no'} | {r.get('attempts', '')} | {r['usd']:.2f} | {r['tokens']:,} | {r['seconds']} |")


def tuned(args, where: Path, env: dict) -> dict:
    """The environment in which both agents use the model and effort asked for, and not those of whoever runs this."""
    model = {args.agent: args.model, OTHER[args.agent]: args.other_model}
    env = env | {k: v for k, v in (("ANTHROPIC_MODEL", model["claude"]), ("CLAUDE_CODE_EFFORT_LEVEL", args.effort)) if v}
    more = [a for k, v in (("model", model["codex"]), ("model_reasoning_effort", args.effort)) if v for a in ("-c", f"{k}={json.dumps(v)}")]
    if not more or not shutil.which("codex"):
        return env
    first = where / "codex-as"
    first.mkdir()
    (first / "codex").write_text(CODEX.format(real=shutil.which("codex"), more=more))
    (first / "codex").chmod(0o755)
    return {**env, "PATH": f"{first}:{env['PATH']}"}


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("kind", choices=["selftest", "single", "related", "fault", "interrupted", "report"])
    ap.add_argument("--agent", choices=["claude", "codex"])
    ap.add_argument("--way", choices=["aoa", "alone"], default="aoa")
    ap.add_argument("--fault", choices=FAULTS)
    ap.add_argument("--set")
    ap.add_argument("--model")
    ap.add_argument("--other-model")
    ap.add_argument("--effort", choices=["low", "medium", "high", "xhigh", "max"])
    ap.add_argument("--aoa", default=shutil.which("aoa"))
    ap.add_argument("--cuts", default="45,45", help="seconds until everything is killed, from the start and from each time it carries on")
    ap.add_argument("--after", type=float, default=8, help="seconds the second agent works before the fault")
    args = ap.parse_args()
    WORK.mkdir(parents=True, exist_ok=True)
    if args.kind == "report":
        return report()
    if args.kind == "selftest":
        return selftest(args)
    if not args.agent or not args.aoa or (args.kind == "fault") != bool(args.fault):
        ap.error("--agent, an aoa binary and, for fault, --fault are needed")
    # What a session of Claude Code leaves in the environment of its commands would change how the agents behave.
    base = {k: v for k, v in os.environ.items() if not k.startswith(("CLAUDE", "AOA_")) or k in ("CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN")}
    for s in sets(args.kind, args.set):
        where = Path(tempfile.mkdtemp(prefix=f"{s['name']}-", dir=WORK))
        env = tuned(args, where, base)
        repo, started = clone(s, where), time.time()
        if args.kind == "fault":
            got = fault_run(args, s, repo, env, started)
        elif args.kind == "interrupted":
            got = interrupted_run(args, s, repo, env, started)
        elif args.way == "alone":
            got = alone(args, s, repo, env, started)
        else:
            p = aoa(args, s, repo, env, [], args.agent)
            out, _ = p.communicate(timeout=5400)
            (where / "stdout").write_text(out)
            got = aoa_result(s, repo, out, started)
        save({"kind": args.kind, "agent": args.agent, "set": s["name"], "way": args.way, "fault": args.fault, "model": args.model, "other_model": args.other_model, "effort": args.effort,
              "at": datetime.now().isoformat(timespec="seconds"), "aoa": sh(f"{shlex.quote(args.aoa)} version", where).stdout.strip().split("\n")[0], "dir": where.name, **got})


if __name__ == "__main__":
    main()
