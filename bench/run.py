"""Local, disposable HTTPS benchmark. Run from the project root as a non-root user."""

import argparse
import base64
import concurrent.futures
import contextlib
import getpass
import itertools
import json
import math
import os
import pathlib
import platform
import random
import secrets
import shutil
import socket
import ssl
import statistics
import subprocess
import tempfile
import time
import urllib.request

P = pathlib.Path
args = argparse.ArgumentParser()
args.add_argument("--out", default="results.json")
args.add_argument("--rounds", type=int, default=3)
args.add_argument("--clients", type=int, nargs="+", default=[16, 64])
args.add_argument(
    "--soak", type=int, default=0, help="additional GitServer reads with 128 clients"
)
args.add_argument("--workers", type=int, default=16)
args = args.parse_args()
out = P(args.out).resolve()
if out.exists():
    raise SystemExit("Choose a new output file")
base = {
    k: v
    for k, v in os.environ.items()
    if not k.startswith(("GIT_", "GITSERVER_", "OTEL_"))
}
base.update(
    GIT_TERMINAL_PROMPT="0",
    GIT_CONFIG_NOSYSTEM="1",
    GIT_CONFIG_GLOBAL=os.devnull,
    NO_PROXY="127.0.0.1",
    no_proxy="127.0.0.1",
    GIT_AUTHOR_NAME="Fixture",
    GIT_COMMITTER_NAME="Fixture",
    GIT_AUTHOR_EMAIL="fixture@example.org",
    GIT_COMMITTER_EMAIL="fixture@example.org",
    GIT_AUTHOR_DATE="2025-01-01T00:00:00Z",
    GIT_COMMITTER_DATE="2025-01-01T00:00:00Z",
)


def run(*a, env=base, data=None, cwd=None):
    p = subprocess.run(
        a, env=env, cwd=cwd, input=data, capture_output=True, timeout=120, check=False
    )
    if p.returncode:
        raise RuntimeError(f"{a[0]} {a[1]}: {p.stderr.decode(errors='replace')[-600:]}")
    return p.stdout.decode().strip()


def port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def certificates():
    run(
        "openssl",
        "req",
        "-x509",
        "-newkey",
        "ec",
        "-pkeyopt",
        "ec_paramgen_curve:P-256",
        "-nodes",
        "-subj",
        "/CN=fixtureCA",
        "-days",
        "1",
        "-keyout",
        "ca.key",
        "-out",
        "ca.pem",
    )
    for role in ("server", "client"):
        run(
            "openssl",
            "req",
            "-newkey",
            "ec",
            "-pkeyopt",
            "ec_paramgen_curve:P-256",
            "-nodes",
            "-subj",
            "/CN=" + role,
            "-keyout",
            role + ".key",
            "-out",
            role + ".csr",
        )
        P("ext").write_text(
            f"subjectAltName=IP:127.0.0.1\nextendedKeyUsage={role}Auth\nbasicConstraints=CA:FALSE\n"
        )
        run(
            "openssl",
            "x509",
            "-req",
            "-in",
            role + ".csr",
            "-CA",
            "ca.pem",
            "-CAkey",
            "ca.key",
            "-CAcreateserial",
            "-days",
            "1",
            "-out",
            role + ".pem",
            "-extfile",
            "ext",
        )


@contextlib.contextmanager
def serve(name, addr, command, env):
    log = P(name + ".log")
    with log.open("wb") as f:
        p = subprocess.Popen(command, env=env, stdout=f, stderr=f)
        try:
            for _ in range(300):
                if p.poll() is not None:
                    raise RuntimeError(log.read_text()[-2000:])
                try:
                    with socket.create_connection(("127.0.0.1", addr), 0.2):
                        break
                except OSError:
                    time.sleep(0.1)
            else:
                raise RuntimeError("startup timed out")
            yield
        finally:
            p.terminate()
            try:
                p.wait(15)
            except subprocess.TimeoutExpired:
                p.kill()
                p.wait()


def gitea_setup(root, addr):
    ini = root / "app.ini"
    ini.write_text(f"""RUN_USER = {getpass.getuser()}
RUN_MODE = prod
[server]
DOMAIN = 127.0.0.1
HTTP_ADDR = 127.0.0.1
HTTP_PORT = {addr}
ROOT_URL = https://127.0.0.1:{addr}/
PROTOCOL = https
CERT_FILE = {root}/server.pem
KEY_FILE = {root}/server.key
DISABLE_SSH = true
OFFLINE_MODE = true
[database]
DB_TYPE = sqlite3
PATH = {root}/gitea.db
SQLITE_JOURNAL_MODE = WAL
[repository]
ROOT = {root}/repos
DEFAULT_BRANCH = main
[security]
INSTALL_LOCK = true
SECRET_KEY = {secrets.token_hex(32)}
INTERNAL_TOKEN = {secrets.token_hex(48)}
[service]
DISABLE_REGISTRATION = true
[actions]
ENABLED = false
[log]
LEVEL = Error
""")
    cmd = ["gitea", "-w", str(root), "-c", str(ini)]
    run(*cmd, "migrate")
    secret = secrets.token_urlsafe(32) + "Aa1!"
    token = (
        run(
            *cmd,
            "admin",
            "user",
            "create",
            "--username",
            "benchuser",
            "--email",
            "bench@example.org",
            "--password-file",
            "-",
            "--must-change-password=false",
            "--access-token",
            "--access-token-scopes",
            "all",
            data=secret.encode(),
        )
        .splitlines()[-1]
        .split()[-1]
    )
    return cmd + ["web"], token


def workload(name, url, env, operation, count, clients, trial):
    def task(i):
        start = time.perf_counter()
        err = None
        try:
            if operation == "clone":
                run("git", "clone", "--bare", "-q", url, f"copy-{i}", env=env)
            elif operation == "fetch":
                run(
                    "git",
                    "-C",
                    f"copy-{i}",
                    "fetch",
                    "--quiet",
                    "--no-tags",
                    url,
                    f"refs/heads/{trial}-{i}:refs/heads/update",
                    env=env,
                )
            elif operation == "push":
                run(
                    "git",
                    "-C",
                    "source",
                    "push",
                    "-q",
                    url,
                    f"{tips[i]}:refs/heads/{trial}-{i}",
                    env=env,
                )
            else:
                if (
                    run("git", "ls-remote", url, "refs/heads/main", env=env).split()[0]
                    != tip
                ):
                    raise ValueError("wrong HEAD")
        except (
            OSError,
            RuntimeError,
            IndexError,
            ValueError,
            subprocess.TimeoutExpired,
        ) as e:
            err = str(e)
        return (time.perf_counter() - start) * 1000, err

    if operation == "fetch":
        for i in range(count):
            shutil.copytree("seed.git", f"copy-{i}")
    with concurrent.futures.ThreadPoolExecutor(max_workers=clients) as pool:
        start = time.perf_counter()
        samples = list(pool.map(task, range(count)))
        elapsed = time.perf_counter() - start
    errors = [e for _, e in samples if e]
    ok = sorted(t for t, e in samples if e is None)
    if operation in ("clone", "fetch"):
        for i, (_, err) in enumerate(samples):
            if not err:
                assert run("git", "-C", f"copy-{i}", "rev-parse", "main") == tip
                if operation == "fetch":
                    assert (
                        run("git", "-C", f"copy-{i}", "rev-parse", "update") == tips[i]
                    )
                run("git", "-C", f"copy-{i}", "fsck", "--strict", "--no-dangling")
            shutil.rmtree(f"copy-{i}", ignore_errors=True)
    if operation == "push":
        refs = run("git", "ls-remote", url, "refs/heads/" + trial + "-*", env=env)
        for i, (_, err) in enumerate(samples):
            if not err:
                assert f"{tips[i]}\trefs/heads/{trial}-{i}" in refs.splitlines()
    if errors:
        print("First failure", errors[0][:300], flush=True)
    row = {
        "server": name,
        "operation": operation,
        "trial": trial,
        "clients": clients,
        "attempts": count,
        "failed": len(errors),
        "seconds": round(elapsed, 5),
        "ops_s": round(len(ok) / elapsed, 2),
        "p50_ms": round(statistics.median(ok), 2) if ok else None,
        "p95_ms": round(ok[math.ceil(0.95 * len(ok)) - 1], 2) if ok else None,
        "latencies_ms": [round(t, 3) for t in ok],
    }
    print(
        name,
        operation,
        trial,
        clients,
        len(errors),
        row["ops_s"],
        row["p95_ms"],
        flush=True,
    )
    results["runs"].append(row)
    out.write_text(json.dumps(results, indent=2) + "\n")


with (
    tempfile.TemporaryDirectory(prefix="gitserver-bench-") as tmp,
    contextlib.ExitStack() as life,
):
    root = P(tmp)
    results = {
        "git": run("git", "version"),
        "gitea": run("gitea", "--version").splitlines()[0],
        "go": run("go", "version"),
        "os": platform.platform(),
        "cpus": len(os.sched_getaffinity(0)),
        "workers": args.workers,
        "runs": [],
    }
    run("go", "build", "-o", root / "host", "./cmd")
    run("go", "build", "-o", root / "baseline-bin", "./bench/baseline")
    os.chdir(root)
    base["HOME"] = tmp
    certificates()
    run("git", "init", "-b", "main", "source")
    rng = random.Random(1831)
    for i in range(64):
        (root / "source" / str(i)).write_bytes(rng.randbytes(16384))
        run("git", "-C", "source", "add", str(i))
        run("git", "-C", "source", "commit", "-qm", str(i))
    tip = run("git", "-C", "source", "rev-parse", "HEAD")
    results["tip"] = tip
    run("git", "clone", "--bare", "--no-local", "source", "seed.git")
    tips = []
    for i in range(sum(args.clients) * args.rounds):
        (root / "source" / "update").write_bytes(rng.randbytes(4096))
        run("git", "-C", "source", "add", "update")
        tree = run("git", "-C", "source", "write-tree")
        tips.append(
            run("git", "-C", "source", "commit-tree", tree, "-p", tip, "-m", str(i))
        )
    base["GIT_SSL_CAINFO"] = str(root / "ca.pem")
    client = dict(
        base,
        GIT_SSL_CERT=str(root / "client.pem"),
        GIT_SSL_KEY=str(root / "client.key"),
    )
    servers = {}
    for name in ("Git", "GitServer", "Gitea"):
        addr = port()
        url = f"https://127.0.0.1:{addr}"
        env = client
        if name == "Gitea":
            cmd, token = gitea_setup(root, addr)
            life.enter_context(
                serve(
                    name,
                    addr,
                    cmd,
                    dict(base, GIT_CONFIG_GLOBAL=str(root / ".gitconfig")),
                )
            )
            request = urllib.request.Request(
                url + "/api/v1/user/repos",
                data=b'{"name":"project","private":true}',
                headers={
                    "Content-Type": "application/json",
                    "Authorization": "token " + token,
                },
            )
            with urllib.request.urlopen(
                request, context=ssl.create_default_context(cafile="ca.pem"), timeout=20
            ) as resp:
                assert resp.status == 201
            header = base64.b64encode(("benchuser:" + token).encode()).decode()
            env = dict(
                base,
                GIT_CONFIG_COUNT="1",
                GIT_CONFIG_KEY_0="http.extraHeader",
                GIT_CONFIG_VALUE_0="Authorization: Basic " + header,
            )
            url += "/benchuser"
            path = root / "repos/benchuser/project.git"
        else:
            path = root / ("baseline" if name == "Git" else "hosted") / "project.git"
            run("git", "init", "--bare", "-b", "main", path)
            if name == "Git":
                cmd = ["./baseline-bin", str(addr), run("git", "--exec-path")]
                life.enter_context(
                    serve(
                        name,
                        addr,
                        cmd,
                        dict(base, GIT_CONFIG_GLOBAL=str(root / ".gitconfig")),
                    )
                )
            else:
                cfg = {
                    "https": f"127.0.0.1:{addr}",
                    "workers": args.workers,
                    "users": [
                        {"name": "writer", "certificate": "client.pem", "metrics": True}
                    ],
                    "repositories": [
                        {"name": "project", "path": str(path), "writers": ["writer"]}
                    ],
                }
                P("host.json").write_text(json.dumps(cfg))
                settings = dict(
                    base,
                    GITSERVER_CA="ca.pem",
                    GITSERVER_CERT="server.pem",
                    GITSERVER_KEY="server.key",
                )
                life.enter_context(
                    serve(name, addr, ["./host", "host", "host.json"], settings)
                )
        url += "/project.git"
        run("git", "-C", "source", "push", "-q", url, "main", env=env)
        assert tip in run("git", "ls-remote", url, "refs/heads/main", env=env)
        servers[name] = (url, env, path)
        print(name, "ready", flush=True)
    all_tips = iter(tips)
    for clients in args.clients:
        for rnd in range(args.rounds):
            tips = list(itertools.islice(all_tips, clients))
            for op, n in (
                ("ls-remote", max(128, clients * 2)),
                ("clone", max(32, clients)),
                ("push", clients),
                ("fetch", clients),
            ):
                order = list(servers)
                for name in order[rnd % 3 :] + order[: rnd % 3]:
                    url, env, path = servers[name]
                    workload(name, url, env, op, n, clients, f"c{clients}-r{rnd}")
                    run("git", "-C", path, "fsck", "--strict", "--no-dangling")
    if args.soak:
        url, env, path = servers["GitServer"]
        workload("GitServer", url, env, "ls-remote", args.soak, 128, "stress")
        workload("GitServer", url, env, "clone", 256, 128, "stress")
        run("git", "-C", path, "fsck", "--strict", "--no-dangling")
    results["fsck"] = "passed"
    out.write_text(json.dumps(results, indent=2) + "\n")

if any(row["failed"] for row in results["runs"]):
    raise SystemExit("Some operations failed. See the results for details.")
