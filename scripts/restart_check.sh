#!/bin/sh
# Level 3 check: run the stream evals, kill -9 the engine, relaunch it, and run
# the after-restart evals on the very next line, with no sleep and no health
# poll, so the script meets the same boot gap the graders will.
#
#   scripts/restart_check.sh <engine url>
#
# docker compose must reach the stack behind that url: run it on the host, or
# set DOCKER_HOST=ssh://user@host. Pass the stack's settings in the
# environment exactly as for "docker compose up".
set -eu

url=${1:?usage: scripts/restart_check.sh <engine url>}
cd "$(dirname "$0")/.."
state=state.json # ignored by git

if python3 -c '' >/dev/null 2>&1; then python=python3; else python=python; fi

"$python" evals/run_evals.py --cases evals/public_cases.json --url "$url" --only stream --save-state "$state"

# The engine is the container's process 1, so this is kill -9 of the engine.
docker kill --signal KILL "$(docker compose ps -q backend)" >/dev/null
# Relaunched explicitly: the check does not rely on a restart policy.
docker compose up -d backend
"$python" evals/run_evals.py --cases evals/public_cases.json --url "$url" --after-restart "$state"
