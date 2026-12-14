# dbSelect: generate, build, test, lint, format, package, and release; the dev stack runs in tmux sessions that log
# under .dev/.

webui_dist := "internal/webui/dist"
backend_session := "dbselect-app-backend"
frontend_session := "dbselect-app-frontend"
log_dir := justfile_directory() / ".dev"
dev_config := log_dir / "config.json"
# The KDC's keytab, ticket cache, and krb5.conf for dbselect@DBSELECT.TEST, which dev/db.sh copies out of its volume.
kerberos_dir := log_dir / "kerberos"
# The AD realm's keytab and ticket cache for alice@AD.DBSELECT.TEST, which `dev/db.sh -a sqlserver` copies out of
# its volume.
ad_dir := log_dir / "ad"
# The trust's ticket cache for dbselect@EAST.DBSELECT.TEST, which `dev/db.sh -a kerberos` copies out of kdc-trust.
trust_dir := log_dir / "trust"
# The compose Oracle's client wallet and its tnsnames.ora, which `dev/db.sh oracle` copies out of the container.
oracle_dir := log_dir / "oracle"
# The test CA that signs the TLS servers' certificate (ClickHouse's, Trino's, and cockroachdb-tls's), which dev/db.sh
# copies out of its volume and the suites trust through SSL_CERT_DIR, with the client certificate Trino takes, its
# key, and its JWT.
tls_dir := log_dir / "tls"
# The SSH servers' client keys and known_hosts, which `dev/db.sh -a sshtunnel` copies out of their volume.
ssh_dir := log_dir / "ssh"
# Each database's own dump and restore tools, run from its server's image (dev/tools/.shim), for the suites'
# dumps.
tools_dir := justfile_directory() / "dev" / "tools"
# What the suites test against, a variable each: the compose servers and the directories above.
test_env := (
    "DBSELECT_TEST_DATABASE_URL='postgres://dbselect:dbselect@localhost:5433/dbselect'"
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
# The older versions' servers, under the profile versions, PostgreSQL's poolers, under poolers, CockroachDB's cluster,
# under cluster, and Trino's access control, under access, and Kerberos's coordinator, balancer, and Oracle, under
# kerberos, and Elasticsearch without security and OpenSearch with its security plugin, under search, which only
# test-db, e2e-engines, and e2e-all start.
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

# The public half of the site's development signing seed: the key a build trusts licenses from. A release passes the production key's.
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
# The image electron-builder packages Linux and Windows in, built from desktop/builder/Dockerfile by `builder-image`:
# electronuserland/builder's rpmbuild and the Wine that NSIS needs, with Java and jsign to sign through Azure Artifact
# Signing.
builder_image := "localhost/dbselect-builder"
# Where the Windows build is signed through Azure Artifact Signing: the account's regional endpoint, and the
# account and certificate profile, as jsign's alias.
windows_sign_endpoint := "eus.codesigning.azure.net"
windows_sign_alias := "hypoxiacodesigning/dbselect"
# The image's home, as this user: electron-builder's downloads and Wine's prefix, kept between runs.
builder_home := env("XDG_CACHE_HOME", home_directory() / ".cache") / "dbselect-builder"
# A command in the builder image is this, then docker's own options, the image, and the command: run as this user,
# with its home and the repository mounted, in desktop/.
builder_run := "docker run --rm --user \"$(id -u):$(id -g)\" -e HOME=/home/builder -v '" + builder_home + "':/home/builder -v '" + justfile_directory() + "':/project -w /project/desktop"

# List available recipes.
default:
    @just --list

# Install every npm project from its lockfile: the SPA, the e2e specs, and the desktop shell.
install:
    cd frontend && npm ci
    cd e2e && npm ci
    cd desktop && npm ci

# Lint proto/, then prove dbselect.license.v1 against the newest release's tag, v<version>: every later build reads a
# key already sold, so the package only adds.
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

# Regenerate everything generated: Protobuf (Go, TypeScript) and the docs' capability table.
gen: check-proto
    rm -rf gen/dbselect && buf generate --path proto/dbselect/v1 --path proto/dbselect/license --path proto/dbselect/release --path proto/dbselect/report
    go run ./cmd/capabilities docs/capabilities.json
    @if [ -d frontend/node_modules ]; then cd frontend && npm run buf:generate; fi

# Write internal/license/revoked.txt from the site's list of revoked licenses, {site}/revoked.txt; a release runs `just site=https://dbselect.app/api sync-revoked` first.
sync-revoked:
    #!/usr/bin/env bash
    set -euo pipefail
    list="$(curl -fsS --max-time 30 "{{site}}/revoked.txt")"
    if [ -n "$list" ] && grep -qvE '^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$' <<<"$list"; then
        echo "{{site}}/revoked.txt holds a line that is not a UUIDv7: nothing written"; exit 1
    fi
    if [ -n "$list" ]; then printf '%s\n' "$list" > internal/license/revoked.txt; else : > internal/license/revoked.txt; fi
    echo "internal/license/revoked.txt: $(grep -c . internal/license/revoked.txt || true) revoked, from {{site}}"

# Build, vet, format-check, and unit-test the Go module; typecheck, format-check, and unit-test the SPA; typecheck and format-check the e2e specs; format-check the desktop shell.
test:
    go build ./... && go vet ./... && go vet -tags devui ./cmd/... && test -z "$(gofmt -l cmd internal | tee /dev/stderr)" && go test ./...
    @if [ -d frontend/node_modules ]; then cd frontend && npm run typecheck && npm run format:check && npm test; fi
    @if [ -d e2e/node_modules ]; then cd e2e && npm run typecheck && npm run format:check; fi
    @if [ -d desktop/node_modules ]; then cd desktop && npm run format:check; fi

# Every suite, before a release.
test-all: test test-db e2e-all e2e-desktop

# Lint and find dead code: lint-public, then golangci-lint and deadcode on the Go module, knip and jscpd on the SPA and the e2e specs.
lint: lint-public
    golangci-lint run ./... && golangci-lint run --build-tags devui ./cmd/... && deadcode -test ./...
    @if [ -d frontend/node_modules ]; then cd frontend && npm run lint; fi
    @if [ -d e2e/node_modules ]; then cd e2e && npm run lint; fi

# Fail on what a public repository must not hold: a path or file of Claude's, a work item, the operator.
lint-public:
    @! git grep -nIE "[.]claude/|C[L]AUDE(\.local)?\.md|a[i]work|\bthe [o]perator(, [0-9]{4}|'s )|(^|[( ])(dbselect(\.app)?:)?[WDUI][0-9]{1,3}([),.:;]| |$)" -- . ':!go.sum' ':!*package-lock.json' ':!gen/' ':!frontend/app/gen/' ':!docs/capabilities.json'

# Format Go, the SPA with the docs, the e2e specs, and the desktop shell.
fmt:
    gofmt -w cmd internal
    @if [ -d frontend/node_modules ]; then cd frontend && npm run format; fi
    @if [ -d e2e/node_modules ]; then cd e2e && npm run format; fi
    @if [ -d desktop/node_modules ]; then cd desktop && npm run format; fi

# bin/dbselect is the release build the desktop app packages; bin/dbselect-dev also serves the app to a browser at
# -ui, for development and the e2e specs.
# Build the SPA, embed it, and compile bin/dbselect and bin/dbselect-dev.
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

# Git-ignored, since the favicon is a Font Awesome Pro icon, and drawn again by every recipe that packages them.
# Draw desktop/icon.png and the Linux icon set, desktop/linux/icons/, from the favicon.
icon: frontend
    cd e2e && node icon.mjs

# The license and notice files of each Go module the release binary links and each npm package the web UI bundles.
# Write desktop/THIRD-PARTY-NOTICES.txt, which every installer ships.
notices: frontend
    node desktop/notices.mjs

# This tree's dev build, built first, or the dev build --binary=<path> or SHOTS_BINARY names, on the demo the harness
# loads into the compose databases. No flag but --binary replaces docs/shots/ whole; --only=<module>,…,
# --shot=<name>,…, --scheme=light|dark, and --out=<dir> add to it, or to <dir>.
# Photograph the app for the docs and dbselect.app's landing page into docs/shots/.
[positional-arguments]
shots *args:
    #!/usr/bin/env bash
    set -euo pipefail
    case " $* " in *" --binary="*) ;; *) [ -n "${SHOTS_BINARY:-}" ] || {{ just_executable() }} build ;; esac
    node e2e/shots.ts "$@"

# Each changed picture beside the committed one, in .dev/shots/diff/ (--base=<commit> to compare with another,
# --out=<dir> to write elsewhere).
# What a retake changed in docs/shots/.
[positional-arguments]
shots-diff *args:
    node e2e/shots-diff.ts "$@"

# The engines' packages under internal/engine/ alone, a suite's beside them under internal/ (sshtunnel), or all, the
# whole module; go test's arguments follow the engines (`just test-db mysql,oracle -run TestPlan`).
# Each engine's suite recreates the same schema on the shared servers, so two runs of one engine's suite take turns.
# Each engine's integration suite, which `just test` skips, on its every server: the engines named by commas, or all.
[positional-arguments]
test-db engines="all" *args:
    #!/usr/bin/env bash
    set -euo pipefail
    for suite in $(if [ "$1" = all ]; then find internal internal/engine -mindepth 1 -maxdepth 1 -type d -printf '%f\n'; else echo "${1//,/ }"; fi | tr ' ' '\n' | sort -u); do
        exec {lock}>"${XDG_RUNTIME_DIR:-/tmp}/dbselect-test-db-$suite.lock"
        flock "$lock"
    done
    dev/db.sh -a "$1"
    pkgs=(./...)
    [ "$1" = all ] || read -ra pkgs <<< "$(for e in ${1//,/ }; do [ -d "internal/engine/$e" ] && printf './internal/engine/%s ' "$e" || printf './internal/%s ' "$e"; done)"
    shift
    {{test_env}} {{versions_env}} DBSELECT_TEST_SSH='{{ssh_dir}}' go test "${pkgs[@]}" "$@"

# The browser, and the servers whose config files the specs change; arguments go to Playwright
# (`just e2e tables.spec.ts -g JSON`).
# Playwright on the app's own screens against bin/dbselect-dev, on PostgreSQL 19 and a SQLite file.
[positional-arguments]
e2e *args: build
    dev/db.sh
    cd e2e && DBSELECT_E2E_ENGINES= {{test_env}} npx playwright test --project=charts --project=config --project=chromium "$@"

# Playwright's arguments follow the engines (`just e2e-engines oracle -g structure`).
# Playwright on each engine's own screens, engines.spec.ts, on its every server: the engines named by commas, or all.
[positional-arguments]
e2e-engines engines="all" *args: build
    #!/usr/bin/env bash
    set -euo pipefail
    dev/db.sh -a "$1"
    export DBSELECT_E2E_ENGINES=$1
    shift
    cd e2e && {{test_env}} {{versions_env}} npx playwright test --project=engines "$@"

# One run, so the projects that run a test at a time run beside the rest; arguments go to Playwright.
# Every spec e2e and e2e-engines run, in one Playwright run.
[positional-arguments]
e2e-all *args: build
    dev/db.sh -a all
    cd e2e && DBSELECT_E2E_ENGINES=all {{test_env}} {{versions_env}} npx playwright test --project=charts --project=config --project=engines --project=chromium "$@"

# The Electron shell around bin/dbselect, driven by Playwright, on a virtual X display where there is one.
e2e-desktop: build
    dev/db.sh
    cd e2e && DBSELECT_E2E_ENGINES= {{test_env}} {{ if os() == "linux" { "xvfb-run -a" } else { "" } }} npx playwright test --project=desktop

# Delete the built SPA, its embedded copy, and the binaries: frontend/build/, bin/, and desktop/bin/.
clean:
    find {{webui_dist}} -mindepth 1 -not -name .gitkeep -delete
    rm -rf frontend/build bin desktop/bin

# Development: the disposable databases (docker-compose.yml), the backend, a dev build, serving the app on :7431 and
# MCP on :7432 when its config turns it on, and Vite on :5179. The backend and Vite run in the dbselect-app-backend
# and dbselect-app-frontend tmux sessions and tee to .dev/backend.log and .dev/frontend.log.

# Start all three.
dev: db dev-backend dev-frontend status

# The suites' recipes add the older versions and the AD realm (`dev/db.sh -a`).
# The compose databases, made ready: every engine's newest, or PostgreSQL 19 and those named (`just db mysql,oracle`).
db engines="all":
    dev/db.sh {{engines}}

# .dev/config.json's saved connections point at the compose databases; config=<path> runs on another file.
# The backend: a dev build by `go run` on .dev/config.json, serving the app on :7431; a no-op while its session runs.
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

# Vite, proxying RPCs to :7431 or to BACKEND_URL; a no-op while its session runs.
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

# Stop all three.
stop: stop-backend stop-frontend stop-db

# Go does not hot-reload: restart the backend once the old one has released :7431, and its MCP listener with it.
restart-backend config=dev_config: stop-backend && (dev-backend config)
    @for i in $(seq 1 60); do ss -ltn 2>/dev/null | grep -q ':7431 ' || break; sleep 0.5; done

# Restart Vite.
restart-frontend: stop-frontend dev-frontend

# Restart the backend and Vite.
restart: restart-backend restart-frontend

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

# Attach to the backend's session; Ctrl-b d detaches.
attach-backend:
    tmux attach -t {{backend_session}}

# Attach to Vite's session; Ctrl-b d detaches.
attach-frontend:
    tmux attach -t {{frontend_session}}

# Open the app in its Electron shell; `just build` makes bin/dbselect, the binary it runs.
desktop:
    [ -f desktop/icon.png ] || {{ just_executable() }} icon
    cd desktop && npm start

# Package the Electron shell, unpacked, for this machine's platform into desktop/dist.
build-desktop: (binaries host_target) icon notices
    cd desktop && npm run build

# Releases: the binary cross-compiled for each target, the installers electron-builder makes around it into
# desktop/dist/, the .mcpb bundle beside them, and the release tree they are added to. Nothing here publishes but
# upload-release.

# A target is electron-builder's os and arch: linux-x64, linux-arm64, win-x64, win-arm64, mac-x64, or mac-arm64.
# Cross-compile the release binary, pure Go, for each target into desktop/bin/<target>/, where the package config takes it.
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

# Every package Linux can make: Linux's and Windows' installers and the .mcpb bundle.
package: package-linux package-windows package-mcpb

# Installing under /opt/dbSelect with /usr/bin/dbselect the binary, made in the builder image, which has rpmbuild.
# The desktop app for Linux: a .deb and an .rpm for x64 and arm64.
package-linux: builder-image (binaries "linux-x64" "linux-arm64") icon notices
    test -f desktop/linux/dbselect.asc || { echo "desktop/linux/dbselect.asc is missing: just repo-key <dir>" >&2; exit 1; }
    {{builder_run}} {{builder_image}} npx electron-builder --linux

# Per user, installing under %LOCALAPPDATA%\Programs\dbSelect, made in the builder image, whose Wine NSIS needs.
# Every executable, the uninstaller, and the installer are signed through Azure Artifact Signing when .env names
# AZURE_TENANT_ID, AZURE_CLIENT_ID, and AZURE_CLIENT_SECRET, an Entra app that holds the certificate profile's signer
# role: a token made here, which alone enters the container, and jsign called by desktop/sign-windows.mjs,
# timestamped, since the profile's certificates last 3 days. Else self-signed when .env names WINDOWS_SIGN_CERT and
# WINDOWS_SIGN_KEY (`just windows-certificate`), by electron-builder's osslsigncode, from a PKCS#12 made for the run
# and deleted after it.
# The desktop app for Windows: an NSIS installer for x64 and one for arm64, signed when .env names a signer.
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

# The builder image, from desktop/builder/Dockerfile, which docker's cache makes once, and its home.
builder-image:
    docker build -q -t '{{builder_image}}' desktop/builder >/dev/null
    mkdir -p '{{builder_home}}'

# Installing as /Applications/dbSelect.app, signed and notarized when the environment holds Apple's credentials. On
# macOS alone, as Codemagic runs it (codemagic.yaml): unproven.
# The desktop app for macOS: a .dmg and a .zip for arm64 and x64.
package-mac: (binaries "mac-arm64" "mac-x64") icon notices
    cd desktop && npx electron-builder --mac

# desktop/mcpb/manifest.json with the version, and the icon, validated and packed.
# The .mcpb bundle that adds the bridge to Claude Desktop on macOS and Windows, into desktop/dist/.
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

# Name both in .env, and keep the key where a lost machine does not take it.
# Make, once, the certificate the Windows build is self-signed with, and its key, into dir, outside the repository.
windows-certificate dir:
    #!/usr/bin/env bash
    set -euo pipefail
    dir=$(realpath -m '{{dir}}')
    case $dir/ in '{{justfile_directory()}}'/*) echo "$dir is inside the repository: make the key outside it" >&2; exit 1 ;; esac
    if [ -e "$dir/dbselect-windows.key" ]; then echo "$dir/dbselect-windows.key exists: the certificate is made once" >&2; exit 1; fi
    mkdir -p -m 700 "$dir"
    (umask 077 && openssl req -quiet -x509 -newkey rsa:3072 -sha256 -days 3650 -noenc -subj '/CN=Hypoxia, LLC/O=Hypoxia, LLC/C=US' -addext 'basicConstraints=critical,CA:FALSE' -addext 'extendedKeyUsage=codeSigning' -keyout "$dir/dbselect-windows.key" -out "$dir/dbselect-windows.crt")
    echo "In .env: WINDOWS_SIGN_CERT=$dir/dbselect-windows.crt and WINDOWS_SIGN_KEY=$dir/dbselect-windows.key"

# Its public half is desktop/linux/dbselect.asc, which every package carries, so commit it; name the secret key in
# .env as REPO_SIGN_KEY, and keep it where a lost machine does not take it.
# Make, once, the key that signs the apt and dnf repositories, into dir, outside the repository.
repo-key dir:
    desktop/release/repo-key.sh '{{dir}}'

# Its builds, SHA256SUMS, and release.json in builds/<version>/, its .deb and .rpm in the apt and dnf repositories,
# and the Flatpak built from the .debs in its OSTree repository, each repository's metadata signed. After `package`
# and the macOS files. The Flatpak's build takes the runtime, SDK, and base from Flathub into the docker volume
# dbselect-release-flatpak, kept between runs.
# Add this version to RELEASES_DIR (.env), append-only.
release:
    RELEASED='{{released}}' desktop/release/release.sh

# This version's Homebrew cask, Scoop manifest, and winget manifests, from its release.json into desktop/dist/channels/.
channels:
    #!/usr/bin/env bash
    set -euo pipefail
    [ ! -f .env ] || { set -a; . ./.env; set +a; }
    release="${RELEASES_DIR:?.env names no RELEASES_DIR}/builds/{{version}}/release.json"
    desktop/channels/generate.sh "$release" desktop/dist/channels

# New builds, packages, and Flatpak objects first, then the metadata.
# Publish the release: copy RELEASES_DIR to dl.dbselect.app's directory on va1.
upload-release:
    desktop/release/upload-release.sh

# Tag a release's commit v<version> and publish its GitHub Release, or bring one up to date: its CHANGELOG.md entry
# and a link to dbselect.app's downloads, with no files of its own. Run on the release's commit, or name it
# (`just github-release 1.0.0 8583b97`). A version's tag never moves.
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

# Which of the three are running.
status:
    @tmux ls 2>/dev/null | grep '^dbselect-app-' || echo "no dbselect-app tmux sessions"
    @for db in postgres:5433 mysql:3307 mariadb:3308 sqlserver:1434 oracle:1522; do \
        ss -ltn 2>/dev/null | grep -q ":${db#*:} " && echo "${db%:*} on :${db#*:}" || echo "no ${db%:*} on :${db#*:} ('just db' starts it)"; \
    done
