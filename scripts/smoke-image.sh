#!/usr/bin/env bash
# Starts a built carma image against Postgres with development auth and fails
# unless the container itself listens on the port, serves /health and Docker
# reports it healthy, polling up to 30 times (one second apart) for each check.
# CI bounds the step with timeout-minutes as the outer limit.
# Usage: scripts/smoke-image.sh IMAGE   (needs CARMA_TEST_DATABASE_URL)
# The database must be a disposable test database: the server runs session
# cleanup and background jobs against it as soon as it starts. Without the
# variable a local run skips; CI (CI set) fails.
set -euo pipefail

image="${1:?usage: smoke-image.sh IMAGE}"
if [ -z "${CARMA_TEST_DATABASE_URL:-}" ]; then
	if [ -n "${CI:-}" ]; then
		echo "CARMA_TEST_DATABASE_URL is required in CI" >&2
		exit 1
	fi
	echo "skipping image smoke test: set CARMA_TEST_DATABASE_URL to a disposable test database to run it"
	exit 0
fi

name="carma-smoke-$$-$RANDOM"
port=4700 # The image's HEALTHCHECK and default PORT.
cid=

cleanup() {
	status=$?
	trap - EXIT
	if [ "$status" -ne 0 ]; then
		echo "::group::container logs"
		docker logs "$cid" 2>&1 || true
		echo "::endgroup::"
		docker inspect --format '{{json .State.Health}}' "$cid" 2>&1 || true
	fi
	# A failed removal is reported with the ID but never changes the exit status.
	docker rm -f "$cid" >/dev/null || echo "failed to remove container $cid" >&2
	exit "$status"
}

# The container shares the host network, so anything already listening on the
# port would answer /health in its place. This only catches a listener that is
# already up; owns_port below covers one that appears while the container starts.
if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then
	echo "port ${port} is already in use on the host" >&2
	exit 1
fi

# Host networking lets the container reach a Postgres published on the host.
# The health flags only shorten the image's 30 s interval; the probe command
# itself is the Dockerfile's HEALTHCHECK.
# Creating and starting are separate so the trap is armed, by container ID,
# before a start failure (such as an OCI error) can leave the created container
# behind. A failed create (such as a name clash) leaves the trap unarmed, so it
# never removes someone else's container.
cid=$(DATABASE_URL="$CARMA_TEST_DATABASE_URL" docker create --name "$name" \
	--network host \
	--env APP_ENV=development --env AUTH_MODE=development --env DATABASE_URL \
	--env METRICS_ADDR=off \
	--health-interval 2s --health-start-period 0s --health-retries 3 \
	"$image")
trap cleanup EXIT
docker start "$cid" >/dev/null

# wait_for DESCRIPTION COMMAND...: retry COMMAND once a second, up to 30 times.
# A container that exited (including one that could not bind the port) fails
# at once, so another listener on the port cannot pass for this container.
wait_for() {
	local what="$1" i
	shift
	for i in $(seq 30); do
		if [ "$(docker inspect --format '{{.State.Running}}' "$cid")" != true ]; then
			echo "container exited while waiting for $what" >&2
			return 1
		fi
		if "$@" 2>/dev/null; then
			echo "$what after ${i} attempt(s)"
			return 0
		fi
		sleep 1
	done
	echo "timed out waiting for $what (30 attempts)" >&2
	return 1
}

# The server binds the port only after it reaches Postgres, so until then a
# listener started by another run would answer both probes. busybox netstat -p
# names a listener's PID and program only for processes in this container's PID
# namespace, so a listener owned by anything else shows "-" and does not match.
owns_port() {
	local listeners
	listeners=$(docker exec "$cid" netstat -ltnp) || return 1
	grep -Eq "[:.]${port}[[:space:]].*LISTEN[[:space:]]+[0-9]+/" <<<"$listeners"
}
serves_health() { curl -fs --noproxy '*' --max-time 2 -o /dev/null "http://127.0.0.1:${port}/health"; }
is_healthy() { [ "$(docker inspect --format '{{.State.Health.Status}}' "$cid")" = healthy ]; }

wait_for "container listening on port ${port}" owns_port
wait_for "/health served" serves_health
wait_for "container healthy" is_healthy
