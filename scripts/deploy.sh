#!/bin/sh
# Deploy from this machine: docker compose runs against the VM's Docker daemon over SSH.
# Volumes are never touched. "backend" and "frontend" rebuild and recreate only that service.
set -eu
cd "$(dirname "$0")/.."

case "${1:-}" in
  backend|frontend) services="--no-deps $1" ;;
  all) services="" ;;
  *) echo "usage: scripts/deploy.sh backend|frontend|all" >&2; exit 2 ;;
esac

if [ -z "${DEPLOY_HOST:-}" ]; then
  DEPLOY_HOST=$(sed -n 's/^DEPLOY_HOST=//p' .env 2>/dev/null | tail -n 1 | tr -d '\r')
fi
if [ -z "$DEPLOY_HOST" ]; then
  echo "DEPLOY_HOST (user@host) is not set in the environment or in .env" >&2
  exit 2
fi

# $services is intentionally unquoted: it expands to separate arguments.
# shellcheck disable=SC2086
DOCKER_HOST="ssh://$DEPLOY_HOST" docker compose up -d --build $services
