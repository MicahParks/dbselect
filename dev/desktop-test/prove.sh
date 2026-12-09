#!/usr/bin/env bash
# Proves a saved connection's password in a Linux desktop's secret stores, each in dbselect-desktop-test with a
# session bus and a virtual display of its own, so nothing reaches this machine's keyring or screen: GNOME Keyring
# and KWallet locked (gnome, kwallet), and a password command through pass and GnuPG's pinentry (pass).
#
#   dev/desktop-test/prove.sh [gnome] [kwallet] [pass]    (none named: all three)
#
# Needs the compose PostgreSQL (just db). Builds the image from the Dockerfile on stdin, the dev binary and the
# secret package's tests into $OUT (a new temporary directory unless set), makes a PostgreSQL role whose password
# only the store under test is given, and drops it at the end. $OUT keeps the logs and the prompts' screenshots.
set -euo pipefail
out=${OUT:-$(mktemp -d -t dbselect-desktop-test.XXXXXX)}
mkdir -p "$out"
out=$(cd "$out" && pwd)
cd "$(dirname "$0")/../.."
here=dev/desktop-test
scenarios=("$@")
[ ${#scenarios[@]} -gt 0 ] || scenarios=(gnome kwallet pass)
postgres=$(docker compose ps --status running -q postgres)
[ -n "$postgres" ] || { echo "the compose PostgreSQL is not running: just db" >&2; exit 1; }

docker build -q -t dbselect-desktop-test - <"$here/Dockerfile" >/dev/null
mkdir -p "$out/bin" "$out/shots" "$out/logs"
CGO_ENABLED=0 go build -tags devui -o "$out/bin/dbselect-dev" ./cmd/dbselect
CGO_ENABLED=0 go test -c -o "$out/bin/secret.test" ./internal/secret/
cp "$here/inside.sh" "$out/bin/"

DB_ROLE=desktop_test_$(head -c 4 /dev/urandom | od -An -tx1 | tr -d ' \n')
DB_PASSWORD=$(head -c 18 /dev/urandom | od -An -tx1 | tr -d ' \n')
export DB_ROLE DB_PASSWORD
psql() { docker exec -i "$postgres" psql -q -v ON_ERROR_STOP=1 -U dbselect -d dbselect; }
psql <<<"CREATE ROLE $DB_ROLE LOGIN PASSWORD '$DB_PASSWORD';"
trap 'psql <<<"DROP ROLE IF EXISTS $DB_ROLE;"' EXIT

failed=0
for scenario in "${scenarios[@]}"; do
    echo "== $scenario"
    docker run --rm --init --user "$(id -u):$(id -g)" --network dbselect_default -e DB_ROLE -e DB_PASSWORD -v "$out:/work" \
        dbselect-desktop-test /work/bin/inside.sh "$scenario" || failed=1
done
echo "logs and screenshots: $out"
exit $failed
