#!/bin/sh
# Backend quality gate. Full run (default): gofmt, vet, golangci-lint and race tests in Docker.
# --fast: gofmt, vet and tests natively (no race detector, no lint).
# Both start a throwaway PostgreSQL container for the tests that need a database.
set -eu

LINT_VERSION=v2.16.0
GO_IMAGE=golang:1.27
DB_IMAGE=postgres:17-alpine
DB_CONTAINER="alert-engine-test-db-$$" # one per run: parallel runs must not remove each other's database

cd "$(dirname "$0")/.."

check_fmt() {
  unformatted=$(gofmt -l .)
  if [ -n "$unformatted" ]; then
    echo "gofmt: these files need formatting:" >&2
    echo "$unformatted" >&2
    exit 1
  fi
}

# Starts the test database and removes it again when the script exits.
start_db() {
  trap 'docker rm -f "$DB_CONTAINER" >/dev/null 2>&1 || true' EXIT
  trap 'exit 130' INT TERM # so that the EXIT trap also runs after Ctrl-C
  # Docker picks a free host port; only --fast, whose tests run on the host, uses it.
  docker run -d --name "$DB_CONTAINER" -e POSTGRES_PASSWORD=test \
    -p 127.0.0.1::5432 "$DB_IMAGE" >/dev/null
  tries=0
  # Asked over TCP: the image's first-start setup server listens on its socket only.
  until docker exec "$DB_CONTAINER" pg_isready -h 127.0.0.1 -q; do
    tries=$((tries + 1))
    if [ "$tries" -ge 60 ]; then
      echo "the test database did not start" >&2
      exit 1
    fi
    sleep 1
  done
}

case "${1:-}" in
  --fast)
    check_fmt
    go vet ./...
    start_db
    db_addr=$(docker port "$DB_CONTAINER" 5432/tcp | tr -d '\r') # 127.0.0.1:<port>
    TEST_DATABASE_URL="postgres://postgres:test@$db_addr/postgres?sslmode=disable" \
      go test -count=1 ./...
    ;;
  --in-container)
    check_fmt
    go vet ./...
    go run "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$LINT_VERSION" run ./...
    go test -race -count=1 ./...
    ;;
  "")
    start_db
    # Repository root as a host path: "pwd -W" gives the Windows form under Git Bash.
    root=$(cd .. && { pwd -W 2>/dev/null || pwd; })
    # The Go container shares the database container's network, so the database is on its localhost.
    MSYS_NO_PATHCONV=1 docker run --rm --network "container:$DB_CONTAINER" \
      -e TEST_DATABASE_URL="postgres://postgres:test@127.0.0.1:5432/postgres?sslmode=disable" \
      -v "$root:/repo" -w /repo/backend \
      -v alert-engine-gomod:/go/pkg/mod -v alert-engine-gobuild:/root/.cache/go-build \
      "$GO_IMAGE" sh scripts/check.sh --in-container
    ;;
  *)
    echo "usage: backend/scripts/check.sh [--fast]" >&2
    exit 2
    ;;
esac
