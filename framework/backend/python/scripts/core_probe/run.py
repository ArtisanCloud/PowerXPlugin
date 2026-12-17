"""Linux-only isolated replica, using a fresh network namespace and synthetic data."""

import argparse
import hashlib
import json
import os
import re
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
EXAMPLE = HERE.parents[1] / "examples" / "serve.py"
IMAGE = "sha256:cd8a4c28bbcb626844f4559438f7a567f8923bed9c43486e9aaa3ad5ef583f17"
PG = "sha256:484e838076e04939d27d3e176e91c86eea96236126023be8d3059761122e579f"
REDIS = "sha256:7f7d30b7fdd09467bac58198a1f166dd69789d348d4fe859cccb20e0cf287fbe"
ids = []


def event(**data):
    print(json.dumps(data), flush=True)


def docker(*args, timeout=150):
    return subprocess.run(
        ["docker", *map(str, args)], capture_output=True, check=True, timeout=timeout
    ).stdout


def ro(source, dest):
    return ["--mount", f"type=bind,src={source},dst={dest},readonly"]


def start(image, args, cmd):
    value = (
        docker(
            "run",
            "-d",
            "--pull",
            "never",
            "--security-opt=no-new-privileges",
            *args,
            image,
            *cmd,
        )
        .decode()
        .strip()
    )
    assert re.fullmatch(r"[a-f0-9]{64}", value)
    ids.append(value)
    info = json.loads(docker("inspect", "--format", "{{json .NetworkSettings.Ports}}", value))
    network = docker("inspect", "--format", "{{.HostConfig.NetworkMode}}", value).decode().strip()
    assert (network == "none" if len(ids) == 1 else network == "container:" + ids[0]) and not info
    event(
        image=image,
        container=value,
        network=network,
        pid=int(docker("inspect", "--format", "{{.State.Pid}}", value)),
    )
    return value


def enter(*cmd, wait=150):
    return docker("exec", ids[0], *cmd, timeout=wait)


def client(*cmd):
    value = subprocess.run(
        ["docker", "exec", ids[0], "/usr/bin/python3", "-B", "/p2lab/inside.py", *cmd],
        timeout=300,
    )
    if value.returncode:
        raise RuntimeError("PROBE_" + cmd[0])


def start_core():
    docker(
        "exec",
        "-d",
        ids[0],
        "/bin/sh",
        "-ec",
        "umask 077; echo $$ >/tmp/core.pid;exec /app/container/entrypoint.sh serve >>/tmp/core.log 2>&1",
    )
    client("health")


def main(keydir, wheel, deps):
    if not wheel.is_file() or not wheel.name.startswith("powerx_plugin-") or wheel.suffix != ".whl":
        raise ValueError("PX_WHEEL_INVALID")
    if not all(
        (deps / item).is_dir() for item in ["grpc", "flask", "psycopg", "fastapi", "uvicorn"]
    ):
        raise ValueError("PX_DEPS_INVALID")
    installed = keydir / "wheel"
    subprocess.run(
        [
            "uv",
            "pip",
            "install",
            "--offline",
            "--no-index",
            "--no-deps",
            "--python-platform",
            "x86_64-unknown-linux-musl",
            "--python-version",
            "3.12",
            "--target",
            str(installed),
            str(wheel),
        ],
        check=True,
        timeout=60,
    )

    event(
        runner=os.getpid(),
        parent=os.getppid(),
        entry="scripts/core_probe/run.py",
        snapshot=wheel.name,
        sha256=hashlib.sha256(wheel.read_bytes()).hexdigest(),
        started=time.time(),
    )
    core = start(
        IMAGE,
        [
            "--network",
            "none",
            "--init",
            "--tmpfs",
            "/data:rw,exec,nosuid,size=768m",
            "--tmpfs",
            "/etc/powerx:rw,nosuid,size=16m",
            "--tmpfs",
            "/tmp:rw,exec,nosuid,size=512m",
            "-e",
            "POWERX_ENV=dev",
            "-e",
            "DEPLOYMENT_ENV=dev",
            "-e",
            "POWERX_MODE=docker",
            "-e",
            "PUBLIC_ORIGIN=http://127.0.0.1:8080",
            "-e",
            "POWERX_CONFIG=/etc/powerx/config.yaml",
            "-e",
            "POWERX_BACKEND_PORT=8080",
            "-e",
            "POWERX_WEB_ADMIN_PORT=3000",
            "-e",
            "POWERX_BACKEND_HOST=127.0.0.1",
            "-e",
            "PADELU_BACKGROUND_WORKERS=0",
            *ro(HERE / "inside.py", "/p2lab/inside.py"),
            *ro(HERE / "fixture", "/p2lab/fixture"),
            *ro(EXAMPLE, "/p2lab/serve.py"),
            *ro(deps, "/p2-deps"),
            *ro(installed, "/p2-wheel"),
            "--entrypoint",
            "/bin/sleep",
        ],
        ["1800"],
    )
    enter("/app/container/entrypoint.sh", "init")
    client("isolated")
    for name in ["postgres-password", "redis-password"]:
        key = keydir / name
        key.write_bytes(enter("cat", "/etc/powerx/" + name))
        # File-only bind, inside host mode 0700 tmpfs directory.
        key.chmod(0o600)
    shared = ["--network", "container:" + core, "--read-only", "--tmpfs", "/tmp"]
    pg = start(
        PG,
        [
            *shared,
            *ro(keydir / "postgres-password", "/run/pgkey"),
            "-e",
            "POSTGRES_DB=powerx",
            "-e",
            "POSTGRES_USER=powerx",
            "-e",
            "POSTGRES_PASSWORD_FILE=/run/pgkey",
            "--tmpfs",
            "/var/run/postgresql",
            "--tmpfs",
            "/var/lib/postgresql/data:rw,size=1g",
        ],
        ["postgres", "-c", "listen_addresses=127.0.0.1"],
    )
    start(
        REDIS,
        [
            *shared,
            *ro(keydir / "redis-password", "/run/redkey"),
            "--tmpfs",
            "/data",
            "--entrypoint",
            "/bin/sh",
        ],
        [
            "-ec",
            'exec redis-server --bind 127.0.0.1 --save "" --requirepass "$(cat /run/redkey)"',
        ],
    )
    for _ in range(160):
        if (
            subprocess.run(
                [
                    "docker",
                    "exec",
                    pg,
                    "pg_isready",
                    "-h",
                    "127.0.0.1",
                    "-U",
                    "powerx",
                    "-d",
                    "powerx",
                ],
                capture_output=True,
            ).returncode
            == 0
        ):
            break
        time.sleep(0.1)
    else:
        raise RuntimeError("PX_LAB_POSTGRES")
    start_core()
    client("setup")
    client("stop")
    start_core()
    client("exercise")
    client("stop")


def shutdown(*_):
    raise SystemExit(130)


def collect():
    state = enter("sh", "-c", "cat /tmp/probe-status.jsonl")
    events = [json.loads(line) for line in state.splitlines()]
    for item in events:
        event(plugin=item)
    checked = [item for item in events if item["stage"] == "db_verified"]
    assert [item["kind"] for item in checked] == ["wsgi", "flask", "fastapi", "wsgi", "wsgi"]
    assert [item["applied"] for item in checked] == [1, 0, 0, 0, 0]
    assert len({item["fingerprint"] for item in checked}) == 1
    assert all(item["schema"] == "px_org_example_demo" for item in checked)
    assert sorted(item["pid"] for item in checked) == sorted(
        item["pid"] for item in events if item["stage"] == "shutdown"
    )
    event(preserved=True, starts=len(checked))


def cleanup():
    for value in ids:
        top = subprocess.run(["docker", "top", value, "-eo", "pid,ppid,comm"], capture_output=True)
        event(processes=[line.split() for line in top.stdout.decode().splitlines()[1:]])
    failures = []
    for value in reversed(ids):
        result = subprocess.run(["docker", "rm", "-fv", value], capture_output=True)
        if result.returncode:
            failures.append(value)
    left = docker("ps", "-aq", "--no-trunc").decode().splitlines()
    assert not failures and not set(ids).intersection(left)
    event(released=len(ids), finished=time.time())


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("wheel", type=Path)
    parser.add_argument("deps", type=Path)
    args = parser.parse_args()
    if sys.platform != "linux" or not __debug__:
        raise SystemExit("PX_LINUX_LAB_REQUIRED")
    endpoint = (
        os.environ.get("DOCKER_HOST")
        or docker("context", "inspect", "-f", "{{.Endpoints.docker.Host}}").decode().strip()
    )
    if not endpoint.startswith("unix:///"):
        raise SystemExit("PX_LOCAL_DOCKER_REQUIRED")
    for sig in (signal.SIGHUP, signal.SIGTERM):
        signal.signal(sig, shutdown)
    os.umask(0o077)
    with tempfile.TemporaryDirectory(dir="/dev/shm") as private:
        try:
            main(Path(private), args.wheel.resolve(), args.deps.resolve())
            collect()
        except subprocess.CalledProcessError as err:
            event(error="process", exit=err.returncode, phase=err.cmd[1])
            raise SystemExit(1) from None
        finally:
            cleanup()
