#!/usr/bin/env bash
# Run only against a new private Unix socket and in-memory cluster.
set -euo pipefail
umask 077
: "${PX_TEST_PYTHON:?}"
: "${PX_TEST_ROOT:?}"
test -x "$PX_TEST_PYTHON"
test "$(stat -c '%a:%u' "$PX_TEST_ROOT")" = "700:$(id -u)"
cd "$(dirname "$0")/.."
image=pgvector/pgvector@sha256:484e838076e04939d27d3e176e91c86eea96236126023be8d3059761122e579f
dir=$(mktemp -d "$PX_TEST_ROOT/p.XXXXXXXX")
sock="$dir/s"
[[ "${#sock}" -lt 94 ]]
mkdir "$sock"
chmod 0777 "$sock"
container=""
cleanup() {
    local result=$?
    if [[ -n "$container" ]]; then
        if [[ $result != 0 ]]; then docker logs --tail 15 "$container"; fi
        docker stop -t 10 "$container" >/dev/null
        docker rm -fv "$container" >/dev/null
        if docker inspect "$container" >/dev/null 2>&1; then exit 1; fi
    fi
    rm -f "$sock/.s.PGSQL.5432" "$sock/.s.PGSQL.5432.lock"
    test ! -S "$sock/.s.PGSQL.5432"
    rmdir "$sock" "$dir"
    printf 'pg_cleanup=ok\n'
}
trap cleanup EXIT
trap 'exit 130' INT TERM
container=$(docker run --pull never -d --network none --read-only \
    --mount "type=bind,src=$sock,dst=/sock" \
    --tmpfs /var/lib/postgresql/data:rw,size=256m --tmpfs /tmp --tmpfs /var/run/postgresql \
    -e POSTGRES_HOST_AUTH_METHOD=trust "$image" postgres \
    -c listen_addresses= -c unix_socket_directories=/var/run/postgresql,/sock)
printf 'pg_runner=%s parent=%s container=%s\n' "$$" "$PPID" "$container"
docker inspect -f 'pid={{.State.Pid}} network={{.HostConfig.NetworkMode}} image={{.Image}} args={{json .Args}}' "$container"
for ((i=0; i<100; i++)); do
    if [[ $(docker inspect -f '{{.State.Running}}' "$container") != true ]]; then exit 1; fi
    if docker exec "$container" sh -c 'test "$(cat /proc/1/comm)" = postgres' >/dev/null 2>&1 && docker exec "$container" pg_isready -U postgres -h /sock >/dev/null 2>&1; then break; fi
    sleep 0.1
done
docker exec "$container" sh -c 'test "$(cat /proc/1/comm)" = postgres'
docker exec "$container" pg_isready -U postgres -h /sock
docker top "$container" -eo pid,ppid,comm
launcher=("$PX_TEST_PYTHON")
if [[ -n "${COVERAGE_FILE:-}" ]]; then
    launcher+=(-m coverage run --append --branch --source powerx_plugin)
fi
env -i PATH="$PATH" PYTHONDONTWRITEBYTECODE=1 PYTHONPATH="${PYTHONPATH:-}" COVERAGE_FILE="${COVERAGE_FILE:-}" \
    PX_TEST_SOCKET="$sock" "${launcher[@]}" -m pytest -q -p no:cacheprovider tests/postgres.py
