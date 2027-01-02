# dbSelect: generate, build, test, lint, format, package, and release; the dev stack runs in tmux sessions that log
# under .dev/.

webui_dist := "internal/webui/dist"
backend_session := "dbselect-app-backend"
frontend_session := "dbselect-app-frontend"
log_dir := justfile_directory() / ".dev"
dev_config := log_dir / "config.json"
# What dev/db.sh copies out of the test servers' volumes: the KDC's keytab, ticket cache, and krb5.conf.
kerberos_dir := log_dir / "kerberos"
# The AD realm's keytab and ticket cache for alice@AD.DBSELECT.TEST.
ad_dir := log_dir / "ad"
# The trust's ticket cache for dbselect@EAST.DBSELECT.TEST.
trust_dir := log_dir / "trust"
# The compose Oracle's client wallet and tnsnames.ora.
oracle_dir := log_dir / "oracle"
# The test CA, which the suites trust through SSL_CERT_DIR, with the client certificate, key, and JWT Trino takes.
tls_dir := log_dir / "tls"
# The SSH servers' client keys and known_hosts.
ssh_dir := log_dir / "ssh"
# Each database's own dump and restore tools, run from its server's image (dev/tools/.shim).
tools_dir := justfile_directory() / "dev" / "tools"
# What the suites test against.
# The PostgreSQL of the app's own specs. Another server here, and other ports in DBSELECT_E2E_PORTS, let a second tree
# run them at the same time.
postgres_url := env("DBSELECT_TEST_DATABASE_URL", "postgres://dbselect:dbselect@localhost:5433/dbselect")
test_env := (
    "DBSELECT_TEST_DATABASE_URL='" + postgres_url + "'"
    + " DBSELECT_TEST_MYSQL_URL='mysql://dbselect:dbselect@localhost:3307/dbselect'"
    + " DBSELECT_TEST_MARIADB_URL='mariadb://dbselect:dbselect@localhost:3308/dbselect'"
    + " DBSELECT_TEST_SQLSERVER_URL='sqlserver://dbselect:Dbselect-1@localhost:1434?database=dbselect&encrypt=true&trustservercertificate=true'"
    + " DBSELECT_TEST_ORACLE_URL='oracle://dbselect:dbselect@localhost:1522/FREEPDB1'"
    + " DBSELECT_TEST_ORACLE_TNS='" + oracle_dir + "'"
    + " DBSELECT_TEST_CLICKHOUSE_URL='clickhouse://dbselect:dbselect@localhost:9001/dbselect'"
    + " DBSELECT_TEST_TRINO_URL='trino://dbselect@localhost:8098/memory/default'"
    + " DBSELECT_TEST_FIREBIRD_URL='firebird://dbselect:dbselect@localhost:3051/var/lib/firebird/data/dbselect.fdb'"
    + " DBSELECT_TEST_COCKROACHDB_URL='postgresql://dbselect@localhost:26258/dbselect?sslmode=disable'"
    + " DBSELECT_TEST_COCKROACHDB_TLS_URL='postgresql://dbselect:dbselect@localhost:26259/dbselect?sslmode=verify-full'"
    + " DBSELECT_TEST_DYNAMODB_URL='dynamodb://dbselect:dbselect@localhost:8002?region=us-east-1&tls=disable'"
    + " DBSELECT_TEST_MONGODB_URL='mongodb://dbselect:dbselect@localhost:27018/dbselect?authSource=admin&replicaSet=rs0'"
    + " DBSELECT_TEST_MONGODB_STANDALONE_URL='mongodb://localhost:27019/dbselect'"
    + " DBSELECT_TEST_MONGODB_TLS_URL='mongodb://localhost:27020/dbselect?tls=true'"
    + " DBSELECT_TEST_MONGODB_SHARDED_URL='mongodb://localhost:27021/dbselect'"
    + " DBSELECT_TEST_REDIS_URL='redis://dbselect:dbselect@localhost:6380/0'"
    + " DBSELECT_TEST_VALKEY_URL='valkey://dbselect:dbselect@localhost:6381/0'"
    + " DBSELECT_TEST_ELASTICSEARCH_URL='https://elastic:dbselect@localhost:9201'"
    + " DBSELECT_TEST_OPENSEARCH_URL='http://localhost:9202'"
    + " DBSELECT_TEST_KERBEROS='" + kerberos_dir + "'"
    + " DBSELECT_TEST_AD='" + ad_dir + "'"
    + " DBSELECT_TEST_KERBEROS_TRUST='" + trust_dir + "'"
    + " DBSELECT_TEST_TLS='" + tls_dir + "'"
    + " SSL_CERT_DIR='" + tls_dir + "'"
    + " DBSELECT_TEST_TOOLS='" + tools_dir + "'"
)
# The older versions and special setups, which only test-db, e2e-engines, and e2e-all start.
versions_env := (
    "DBSELECT_TEST_SQLSERVER2019_URL='sqlserver://dbselect:Dbselect-1@localhost:1436?database=dbselect&encrypt=true&trustservercertificate=true'"
    + " DBSELECT_TEST_SQLSERVER2022_URL='sqlserver://dbselect:Dbselect-1@localhost:1437?database=dbselect&encrypt=true&trustservercertificate=true'"
    + " DBSELECT_TEST_POSTGRES18_URL='postgres://dbselect:dbselect@localhost:5418/dbselect'"
    + " DBSELECT_TEST_POSTGRES17_URL='postgres://dbselect:dbselect@localhost:5417/dbselect'"
    + " DBSELECT_TEST_POSTGRES16_URL='postgres://dbselect:dbselect@localhost:5416/dbselect'"
    + " DBSELECT_TEST_POSTGRES15_URL='postgres://dbselect:dbselect@localhost:5415/dbselect'"
    + " DBSELECT_TEST_POSTGRES14_URL='postgres://dbselect:dbselect@localhost:5414/dbselect'"
    + " DBSELECT_TEST_PGBOUNCER_URL='postgres://dbselect:dbselect@localhost:6432/pooled'"
    + " DBSELECT_TEST_PGBOUNCER_PREPARED_URL='postgres://dbselect:dbselect@localhost:6433/pooled_prepared'"
    + " DBSELECT_TEST_SUPAVISOR_URL='postgres://dbselect.dbselect:dbselect@localhost:6543/pooled_supavisor'"
    + " DBSELECT_TEST_MYSQL80_URL='mysql://dbselect:dbselect@localhost:3309/dbselect'"
    + " DBSELECT_TEST_MARIADB106_URL='mariadb://dbselect:dbselect@localhost:3310/dbselect'"
    + " DBSELECT_TEST_MARIADB1011_URL='mariadb://dbselect:dbselect@localhost:3311/dbselect'"
    + " DBSELECT_TEST_MARIADB114_URL='mariadb://dbselect:dbselect@localhost:3312/dbselect'"
    + " DBSELECT_TEST_ORACLE21_URL='oracle://dbselect:dbselect@localhost:1523/XEPDB1'"
    + " DBSELECT_TEST_ORACLE18_URL='oracle://dbselect:dbselect@localhost:1524/XEPDB1'"
    + " DBSELECT_TEST_COCKROACHDB_CLUSTER_URL='postgresql://dbselect@localhost:26260,localhost:26261,localhost:26262/dbselect?sslmode=disable'"
    + " DBSELECT_TEST_TRINO_ACCESS_URL='trino://dbselect:dbselect@localhost:1526/memory/default?SSL=true'"
    + " DBSELECT_TEST_TRINO_KERBEROS_URL='trino://localhost:8446/memory'"
    + " DBSELECT_TEST_TRINO_LB_URL='trino://localhost:8445/memory'"
    + " DBSELECT_TEST_ORACLE_ELSEWHERE_URL='oracle://dbselect:dbselect@localhost:1525/XEPDB1'"
    + " DBSELECT_TEST_ELASTICSEARCH_INSECURE_URL='http://localhost:9204'"
    + " DBSELECT_TEST_OPENSEARCH_SECURE_URL='https://admin:Dbselect-search-1@localhost:9203'"
)

# The key a build trusts licenses from: the development seed's public half. A release passes the production key's.
license_public_key := "bDPzMWkauMlPLD4rhxptGTi5DSiu7NML3aWfpbJtX8Y="
# When the build's commit was made: a license key covers the builds released before its updates end.
released := `git log -1 --format=%cI`
license_pkg := "github.com/MicahParks/dbselect/internal/license"
# The public half of the site's development release seed: the key a build trusts the list of released versions
# from. A release passes the production key's.
release_public_key := "bn8zo/AAy4meVXfhYLbE7mZZi24ZFMV+Yy1s48HxIOw="
release_pkg := "github.com/MicahParks/dbselect/internal/release"
# The version, semver, from its one source, the desktop app's package.json: the binary and every installer carry it.
version := `jq -r .version desktop/package.json`
# Where crash reports, usage counts, and support messages go: the site's dev backend. A release
# is built with `just site=https://dbselect.app/api …`; an empty one sends nothing.
site := "http://localhost:8082/api"
report_pkg := "github.com/MicahParks/dbselect/internal/report"
ldflags := (
    "-X " + license_pkg + ".publicKey=" + license_public_key
    + " -X " + license_pkg + ".released=" + released
    + " -X " + license_pkg + ".version=" + version
    + " -X " + release_pkg + ".publicKey=" + release_public_key
    + " -X " + report_pkg + ".site=" + site
)
# This machine's desktop target, electron-builder's os and arch.
host_target := (if os() == "windows" { "win" } else if os() == "macos" { "mac" } else { "linux" }) + "-" + (if arch() == "aarch64" { "arm64" } else { "x64" })
# The image electron-builder packages Linux and Windows in, built from desktop/builder/Dockerfile.
builder_image := "localhost/dbselect-builder"
# Azure Artifact Signing: the account's regional endpoint, and the account and certificate profile.
windows_sign_endpoint := "eus.codesigning.azure.net"
windows_sign_alias := "hypoxiacodesigning/dbselect"
# The image's home, as this user: electron-builder's downloads and Wine's prefix, kept between runs.
builder_home := env("XDG_CACHE_HOME", home_directory() / ".cache") / "dbselect-builder"
# A command in the builder image: this, then docker's own options, the image, and the command.
builder_run := "docker run --rm --user \"$(id -u):$(id -g)\" -e HOME=/home/builder -v '" + builder_home + "':/home/builder -v '" + justfile_directory() + "':/project -w /project/desktop"

# List available recipes.
default:
    @just --list

# Install every npm project from its lockfile.
install:
    cd frontend && npm ci
    cd e2e && npm ci
    cd desktop && npm ci

# Lint proto/, and prove dbselect.license.v1 only adds to the newest release's: a sold key must keep verifying.
check-proto:
    #!/usr/bin/env bash
    set -euo pipefail
    buf lint
    tag=$(git tag -l 'v*' --sort=-v:refname | head -n1)
    [ -n "$tag" ] || { echo "check-proto: no release tag v<version>: git fetch --tags"; exit 1; }
    if ! buf breaking --against ".git#tag=$tag" --path proto/dbselect/license; then
        echo "check-proto: proto/dbselect/license/ breaks a key sold by $tag: add beside, never renumber, rename, or remove"
        exit 1
    fi

# Regenerate the Protobuf code and docs/capabilities.json.
gen: check-proto
    rm -rf gen/dbselect && buf generate --path proto/dbselect/v1 --path proto/dbselect/license --path proto/dbselect/release --path proto/dbselect/report
    go run ./cmd/capabilities docs/capabilities.json
    @if [ -d frontend/node_modules ]; then cd frontend && npm run buf:generate; fi

# An empty answer would un-revoke every key in the next release, so it is taken only where the list holds none, and
# only as the site sends its list, as text/plain; charset=utf-8: a proxy's empty page is not the list.
# Write internal/license/revoked.txt from {site}/revoked.txt; a release runs it first, with site=https://dbselect.app/api.
sync-revoked:
    #!/usr/bin/env bash
    set -euo pipefail
    answer="$(curl -fsS --max-time 30 -w '\n%{content_type}' "{{site}}/revoked.txt")"
    type="${answer##*$'\n'}"
    list="$(printf '%s' "${answer%$'\n'*}")"
    if [ -n "$list" ] && grep -qvE '^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$' <<<"$list"; then
        echo "{{site}}/revoked.txt holds a line that is not a UUIDv7: nothing written"; exit 1
    fi
    if [ -z "$list" ]; then
        held="$(grep -c . internal/license/revoked.txt || true)"
        if [ "$held" != 0 ]; then
            echo "{{site}}/revoked.txt is empty, and internal/license/revoked.txt holds $held revoked: nothing written. If none is revoked any more, empty the file by hand"; exit 1
        fi
        if [ "$type" != "text/plain; charset=utf-8" ]; then
            echo "{{site}}/revoked.txt is empty and is not the site's list (its content type is '$type'): nothing written"; exit 1
        fi
    fi
    if [ -n "$list" ]; then printf '%s\n' "$list" > internal/license/revoked.txt; else : > internal/license/revoked.txt; fi
    echo "internal/license/revoked.txt: $(grep -c . internal/license/revoked.txt || true) revoked, from {{site}}"

# Build, vet, typecheck, format-check, and unit-test everything; the integration tests skip.
test:
    go build ./... && go vet ./... ./internal/testdata && go vet -tags devui ./cmd/... && test -z "$(gofmt -l cmd internal | tee /dev/stderr)" && go test ./... ./internal/testdata
    @if [ -d frontend/node_modules ]; then cd frontend && npm run typecheck && npm run format:check && npm test; fi
    @if [ -d e2e/node_modules ]; then cd e2e && npm run typecheck && npm run format:check; fi
    @if [ -d desktop/node_modules ]; then cd desktop && npm run format:check; fi

# Every suite, before a release, the slow integration tests on every version too.
test-all: test && e2e-all e2e-desktop
    DBSELECT_TEST_EVERY_VERSION=1 "{{just_executable()}}" test-db

# Lint, and find dead code, duplicates, and what a public repository must not hold.
lint: lint-public
    golangci-lint run ./... ./internal/testdata && golangci-lint run --build-tags devui ./cmd/... && deadcode -test ./...
    @if [ -d frontend/node_modules ]; then cd frontend && npm run lint; fi
    @if [ -d e2e/node_modules ]; then cd e2e && npm run lint; fi

# Fail on a reference a public repository must not hold.
lint-public:
    @! git grep -nIE "[.]claude/|C[L]AUDE(\.local)?\.md|a[i]work|\bthe [o]perator(, [0-9]{4}|'s )|(^|[( ])(dbselect(\.app)?:)?[WDUI][0-9]{1,3}([),.:;]| |$)" -- . ':!go.sum' ':!*package-lock.json' ':!gen/' ':!frontend/app/gen/' ':!docs/capabilities.json'

# Format Go, the SPA with the docs, the e2e specs, and the desktop shell.
fmt:
    gofmt -w cmd internal
    @if [ -d frontend/node_modules ]; then cd frontend && npm run format; fi
    @if [ -d e2e/node_modules ]; then cd e2e && npm run format; fi
    @if [ -d desktop/node_modules ]; then cd desktop && npm run format; fi

# Build the SPA, embed it, and compile bin/dbselect (release) and bin/dbselect-dev (also serves a browser at -ui).
build: embed backend

# Build the SPA into frontend/build/.
frontend:
    cd frontend && npm run build

# Copy the built SPA into internal/webui/dist/, which the binary embeds.
embed: frontend
    find {{webui_dist}} -mindepth 1 -not -name .gitkeep -delete
    cp -r frontend/build/client/. {{webui_dist}}/

# Compile bin/dbselect and bin/dbselect-dev around the SPA embedded last.
backend:
    go build -ldflags '{{ldflags}}' -o bin/dbselect ./cmd/dbselect
    go build -tags devui -ldflags '{{ldflags}}' -o bin/dbselect-dev ./cmd/dbselect

# Draw desktop/icon.png and desktop/linux/icons/ from the favicon; git-ignored, since it is a Font Awesome Pro icon.
icon: frontend
    cd e2e && node icon.mjs

# Write desktop/THIRD-PARTY-NOTICES.txt, the licenses of what the binary and the web UI bundle.
notices: frontend
    node desktop/notices.mjs

# With no flag but --binary=<path> it replaces docs/shots/ whole; the others add to it, or to --out=<dir>.
# Photograph the app into docs/shots/: all, or --shot=<name>,…, --only=<module>,…, --scheme=light|dark.
[positional-arguments]
shots *args:
    #!/usr/bin/env bash
    set -euo pipefail
    case " $* " in *" --binary="*) ;; *) [ -n "${SHOTS_BINARY:-}" ] || {{ just_executable() }} build ;; esac
    node e2e/shots.ts "$@"

# Compare docs/shots/ with the committed pictures, or --base=<commit>, as sheets in .dev/shots/diff/ or --out=<dir>.
[positional-arguments]
shots-diff *args:
    node e2e/shots-diff.ts "$@"

# Each engine's suite recreates the same schema on the shared servers, so two runs of one take turns.
# Some slow tests run on the newest and the oldest version alone, unless DBSELECT_TEST_EVERY_VERSION is set.
# Integration tests of the engines named by commas, or all, on every version (`just test-db mysql,oracle -run TestPlan`).
[positional-arguments]
test-db engines="all" *args:
    #!/usr/bin/env bash
    set -euo pipefail
    for suite in $(if [ "$1" = all ]; then find internal internal/engine -mindepth 1 -maxdepth 1 -type d -printf '%f\n'; else echo "${1//,/ }"; fi | tr ' ' '\n' | sort -u); do
        exec {lock}>"${XDG_RUNTIME_DIR:-/tmp}/dbselect-test-db-$suite.lock"
        flock "$lock"
    done
    dev/db.sh -a "$1"
    pkgs=(./... ./internal/testdata)
    [ "$1" = all ] || read -ra pkgs <<< "$(for e in ${1//,/ }; do [ -d "internal/engine/$e" ] && printf './internal/engine/%s ' "$e" || printf './internal/%s ' "$e"; done)"
    shift
    {{test_env}} {{versions_env}} DBSELECT_TEST_SSH='{{ssh_dir}}' go test -timeout 30m "${pkgs[@]}" "$@"

# Playwright on the app's own screens, on PostgreSQL and SQLite (`just e2e tables.spec.ts -g JSON`).
[positional-arguments]
e2e *args: build
    dev/db.sh
    cd e2e && DBSELECT_E2E_ENGINES= {{test_env}} npx playwright test --project=charts --project=config --project=chromium "$@"

# Playwright on the screens of the engines named by commas, or all (`just e2e-engines oracle -g structure`).
[positional-arguments]
e2e-engines engines="all" *args: build
    #!/usr/bin/env bash
    set -euo pipefail
    dev/db.sh -a "$1"
    export DBSELECT_E2E_ENGINES=$1
    shift
    cd e2e && {{test_env}} {{versions_env}} npx playwright test --project=engines "$@"

# Every browser spec but the desktop shell's, in one Playwright run.
[positional-arguments]
e2e-all *args: build
    dev/db.sh -a all
    cd e2e && DBSELECT_E2E_ENGINES=all {{test_env}} {{versions_env}} npx playwright test --project=charts --project=config --project=engines --project=chromium "$@"

# Playwright on the Electron shell around bin/dbselect (`just e2e-desktop -g Dump`).
[positional-arguments]
e2e-desktop *args: build
    dev/db.sh
    cd e2e && DBSELECT_E2E_ENGINES= {{test_env}} {{ if os() == "linux" { "xvfb-run -a" } else { "" } }} npx playwright test --project=desktop "$@"

# Start the databases, the backend (:7431, MCP on :7432), and Vite (:5179), logging under .dev/.
dev: db dev-backend dev-frontend status

# Start the compose databases: every engine's newest, or PostgreSQL and those named (`just db mysql,oracle`).
db engines="all":
    dev/db.sh {{engines}}

# Start the backend on .dev/config.json, or config=<path>; a no-op while its session runs.
dev-backend config=dev_config:
    @mkdir -p "{{log_dir}}"
    @cfg="$(realpath -m "{{config}}")"; \
    if [ ! -f "$cfg" ]; then \
        echo "$cfg is missing; DEVELOPMENT.md § Run in development shows its contents"; exit 1; \
    elif tmux has-session -t {{backend_session}} 2>/dev/null; then \
        echo "{{backend_session}} is already running ('just restart-backend' restarts it)"; \
    else \
        tmux new-session -d -s {{backend_session}} -c "{{justfile_directory()}}" \
            "go run -tags devui -ldflags '{{ldflags}}' ./cmd/dbselect -ui localhost:7431 -config '$cfg' 2>&1 | tee '{{log_dir}}/backend.log'"; \
        echo "started {{backend_session}} on $cfg ('just logs-backend' tails its log)"; \
    fi

# Start Vite, proxying RPCs to :7431 or to BACKEND_URL; a no-op while its session runs.
dev-frontend:
    @mkdir -p "{{log_dir}}"
    @if tmux has-session -t {{frontend_session}} 2>/dev/null; then \
        echo "{{frontend_session}} is already running ('just restart-frontend' restarts it)"; \
    else \
        tmux new-session -d -s {{frontend_session}} -c "{{justfile_directory()}}/frontend" \
            "${BACKEND_URL:+BACKEND_URL=$BACKEND_URL }npm run dev 2>&1 | tee '{{log_dir}}/frontend.log'"; \
        echo "started {{frontend_session}} ('just logs-frontend' tails its log)"; \
    fi

# Stop the backend's session.
stop-backend:
    @tmux kill-session -t {{backend_session}} 2>/dev/null || true

# Stop Vite's session.
stop-frontend:
    @tmux kill-session -t {{frontend_session}} 2>/dev/null || true

# Stop the compose databases, which keep their data.
stop-db:
    docker compose --profile '*' stop

# Stop the backend, Vite, and the databases.
stop: stop-backend stop-frontend stop-db

# Restart the backend: Go does not hot-reload.
restart-backend config=dev_config: stop-backend && (dev-backend config)
    @for i in $(seq 1 60); do ss -ltn 2>/dev/null | grep -q ':7431 ' || break; sleep 0.5; done

# Restart Vite.
restart-frontend: stop-frontend dev-frontend

# The last n lines of the backend's log.
logs-backend n="100":
    @tail -n {{n}} "{{log_dir}}/backend.log" 2>/dev/null || echo "no backend log yet ('just dev-backend' starts it)"

# The last n lines of Vite's log.
logs-frontend n="100":
    @tail -n {{n}} "{{log_dir}}/frontend.log" 2>/dev/null || echo "no frontend log yet ('just dev-frontend' starts it)"

# The last n lines of both logs.
logs n="100":
    @echo "=== backend ==="; {{ just_executable() }} logs-backend {{n}}
    @echo "=== frontend ==="; {{ just_executable() }} logs-frontend {{n}}

# Open the app in its Electron shell, around the bin/dbselect that `just build` made.
desktop:
    [ -f desktop/icon.png ] || {{ just_executable() }} icon
    cd desktop && npm start

# Package the Electron shell, unpacked, for this machine's platform into desktop/dist.
build-desktop: (binaries host_target) icon notices
    cd desktop && npm run build

# Of the recipes below, only upload-release and github-release publish.

# Cross-compile the release binary into desktop/bin/<target>/, for each of linux, win, or mac, -x64 or -arm64.
[positional-arguments]
binaries +targets: embed
    #!/usr/bin/env bash
    set -euo pipefail
    for target in "$@"; do
        case ${target%-*} in linux) goos=linux exe= ;; win) goos=windows exe=.exe ;; mac) goos=darwin exe= ;; *) echo "no target $target" >&2; exit 1 ;; esac
        case ${target#*-} in x64) goarch=amd64 ;; arm64) goarch=arm64 ;; *) echo "no target $target" >&2; exit 1 ;; esac
        CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go build -trimpath -ldflags '-s -w {{ldflags}}' -o "desktop/bin/$target/dbselect$exe" ./cmd/dbselect
        chmod 755 "desktop/bin/$target/dbselect$exe"
    done

# Make every package Linux can: Linux's and Windows' installers and the .mcpb bundle.
package: package-linux package-windows package-mcpb

# Make the desktop app's .deb and .rpm, for x64 and arm64.
package-linux: builder-image (binaries "linux-x64" "linux-arm64") icon notices
    test -f desktop/linux/dbselect.asc || { echo "desktop/linux/dbselect.asc is missing: just repo-key <dir>" >&2; exit 1; }
    {{builder_run}} {{builder_image}} npx electron-builder --linux

# Signed through Azure Artifact Signing when .env names AZURE_TENANT_ID, AZURE_CLIENT_ID, and AZURE_CLIENT_SECRET,
# whose token alone enters the container; else self-signed when it names WINDOWS_SIGN_CERT and WINDOWS_SIGN_KEY.
# Make the desktop app's NSIS installers, for x64 and arm64, signed when .env names a signer.
package-windows: builder-image (binaries "win-x64" "win-arm64") icon notices
    #!/usr/bin/env bash
    set -euo pipefail
    [ ! -f .env ] || { set -a; . ./.env; set +a; }
    signing=()
    config=()
    if [ -n "${AZURE_CLIENT_SECRET:-}" ]; then
        : "${AZURE_TENANT_ID:?.env names AZURE_CLIENT_SECRET without AZURE_TENANT_ID}" "${AZURE_CLIENT_ID:?.env names AZURE_CLIENT_SECRET without AZURE_CLIENT_ID}"
        reply=$(printf %s "$AZURE_CLIENT_SECRET" | curl -sS --fail-with-body "https://login.microsoftonline.com/$AZURE_TENANT_ID/oauth2/v2.0/token" \
            --data-urlencode grant_type=client_credentials --data-urlencode "client_id=$AZURE_CLIENT_ID" \
            --data-urlencode client_secret@- --data-urlencode scope=https://codesigning.azure.net/.default) || {
            echo "Azure sign-in failed: $(jq -r '.error_description // empty' <<<"$reply" | head -n 1)" >&2
            exit 1
        }
        AZURE_SIGN_TOKEN=$(jq -r .access_token <<<"$reply")
        export AZURE_SIGN_TOKEN
        signing=(-e AZURE_SIGN_TOKEN -e AZURE_SIGN_ENDPOINT='{{windows_sign_endpoint}}' -e AZURE_SIGN_ALIAS='{{windows_sign_alias}}')
        config=(-c.win.signtoolOptions.sign=./sign-windows.mjs -c.forceCodeSigning=true)
    elif [ -n "${WINDOWS_SIGN_CERT:-}" ] && [ -n "${WINDOWS_SIGN_KEY:-}" ]; then
        sign=$(mktemp -d)
        trap 'rm -rf "$sign"' EXIT
        WIN_CSC_KEY_PASSWORD=$(openssl rand -hex 24)
        export WIN_CSC_KEY_PASSWORD
        openssl pkcs12 -export -name dbSelect -in "$WINDOWS_SIGN_CERT" -inkey "$WINDOWS_SIGN_KEY" -out "$sign/sign.p12" -passout env:WIN_CSC_KEY_PASSWORD
        signing=(-v "$sign:/sign:ro" -e WIN_CSC_LINK=/sign/sign.p12 -e WIN_CSC_KEY_PASSWORD)
    else
        echo "unsigned: .env names neither AZURE_CLIENT_SECRET nor WINDOWS_SIGN_CERT and WINDOWS_SIGN_KEY" >&2
    fi
    {{builder_run}} "${signing[@]}" {{builder_image}} npx electron-builder --win "${config[@]}"

# Build the image that packages Linux and Windows, and make its home.
builder-image:
    docker build -q -t '{{builder_image}}' desktop/builder >/dev/null
    mkdir -p '{{builder_home}}'

# Make the desktop app's .dmg and .zip on macOS, signed and notarized when the environment holds Apple's credentials.
package-mac: (binaries "mac-arm64" "mac-x64") icon notices
    cd desktop && npx electron-builder --mac

# Make the .mcpb bundle that adds the bridge to Claude Desktop.
package-mcpb: icon
    #!/usr/bin/env bash
    set -euo pipefail
    stage=$(mktemp -d)
    trap 'rm -rf "$stage"' EXIT
    jq --arg version '{{version}}' '.version = $version' desktop/mcpb/manifest.json > "$stage/manifest.json"
    cp desktop/icon.png "$stage/icon.png"
    cd desktop
    npx mcpb validate "$stage/manifest.json"
    npx mcpb pack "$stage" 'dist/dbSelect-{{version}}.mcpb'

# Keep a copy of the key where a lost machine does not take it.
# Make, once, the self-signed Windows certificate and its key, into dir, outside the repository.
windows-certificate dir:
    #!/usr/bin/env bash
    set -euo pipefail
    dir=$(realpath -m '{{dir}}')
    case $dir/ in '{{justfile_directory()}}'/*) echo "$dir is inside the repository: make the key outside it" >&2; exit 1 ;; esac
    if [ -e "$dir/dbselect-windows.key" ]; then echo "$dir/dbselect-windows.key exists: the certificate is made once" >&2; exit 1; fi
    mkdir -p -m 700 "$dir"
    (umask 077 && openssl req -quiet -x509 -newkey rsa:3072 -sha256 -days 3650 -noenc -subj '/CN=Hypoxia, LLC/O=Hypoxia, LLC/C=US' -addext 'basicConstraints=critical,CA:FALSE' -addext 'extendedKeyUsage=codeSigning' -keyout "$dir/dbselect-windows.key" -out "$dir/dbselect-windows.crt")
    echo "In .env: WINDOWS_SIGN_CERT=$dir/dbselect-windows.crt and WINDOWS_SIGN_KEY=$dir/dbselect-windows.key"

# Commit its public half, desktop/linux/dbselect.asc; name the secret key in .env as REPO_SIGN_KEY, and keep a copy
# where a lost machine does not take it.
# Make, once, the key that signs the apt, dnf, and Flatpak repositories, into dir, outside the repository.
repo-key dir:
    desktop/release/repo-key.sh '{{dir}}'

# Add this version to RELEASES_DIR (.env), append-only, after `package` and with the macOS files in desktop/dist/.
release:
    RELEASED='{{released}}' desktop/release/release.sh

# Write this version's Homebrew cask, Scoop manifest, and winget manifests into desktop/dist/channels/.
channels:
    #!/usr/bin/env bash
    set -euo pipefail
    [ ! -f .env ] || { set -a; . ./.env; set +a; }
    release="${RELEASES_DIR:?.env names no RELEASES_DIR}/builds/{{version}}/release.json"
    desktop/channels/generate.sh "$release" desktop/dist/channels

# Publish the release: copy RELEASES_DIR to dl.dbselect.app, new files first and the metadata last.
upload-release:
    desktop/release/upload-release.sh

# Run on the release's commit, or name it (`just github-release 1.0.0 8583b97`). A version's tag never moves.
# Tag a release's commit v<version>, push the tag, and publish or update its GitHub Release from CHANGELOG.md.
github-release release=version commit="HEAD":
    #!/usr/bin/env bash
    set -euo pipefail
    tag=v{{release}}
    commit=$(git rev-parse --verify '{{commit}}^{commit}')
    at=$(git show "$commit:desktop/package.json" | jq -r .version)
    [ "$at" = '{{release}}' ] || { echo "$commit is version $at, not {{release}}"; exit 1; }
    notes=$(go run ./cmd/changelog github '{{release}}')
    if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
        [ "$(git rev-parse "$tag^{commit}")" = "$commit" ] || { echo "$tag is on another commit: a version's tag never moves"; exit 1; }
    else
        git tag -s -m "dbSelect {{release}}" "$tag" "$commit"
    fi
    git push origin "refs/tags/$tag"
    if gh release view "$tag" >/dev/null 2>&1; then
        gh release edit "$tag" --title "dbSelect {{release}}" --notes "$notes"
    else
        gh release create "$tag" --verify-tag --title "dbSelect {{release}}" --notes "$notes"
    fi

# Show which of the backend, Vite, and the databases are running.
status:
    @tmux ls 2>/dev/null | grep '^dbselect-app-' || echo "no dbselect-app tmux sessions"
    @for db in postgres:5433 mysql:3307 mariadb:3308 sqlserver:1434 oracle:1522; do \
        ss -ltn 2>/dev/null | grep -q ":${db#*:} " && echo "${db%:*} on :${db#*:}" || echo "no ${db%:*} on :${db#*:} ('just db' starts it)"; \
    done
