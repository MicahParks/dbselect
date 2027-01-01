#!/usr/bin/env bash
# The compose databases, each made ready for the suites: PostgreSQL 19, the KDC,
# and the test CA always, which the app's own specs and `just dev` need, then each named engine's newest servers.
# Engines are named apart by commas or spaces, `all` every engine; -a adds each one's older versions, its AD realm,
# PostgreSQL's poolers, CockroachDB's cluster, Trino's access control, Kerberos's two trusting realms, and
# Elasticsearch's and OpenSearch's other sign-ins, which only the suites start.
#
#   dev/db.sh [-a] [all | engine[,engine…]]
set -euo pipefail
cd "$(dirname "$0")/.."

# An engine is a package under internal/engine/, sshtunnel the SSH tunnel's suite (internal/sshtunnel) and kerberos
# Kerberos's (internal/kerberos) beside them, datacompare the data compare's (internal/datacompare) and convert the
# converter's (internal/convert), which run between every two of six engines, mcpserver the AI clients' server's
# (internal/mcpserver) and server the app's own (internal/server), and every compose service is the base's or one
# engine's.
base="postgres kdc tls"
declare -A newest=(
    [postgres]="cockroachdb cockroachdb-tls"
    [mysql]="mysql mariadb"
    [sqlserver]="sqlserver"
    [oracle]="oracle"
    [clickhouse]="clickhouse clickhouse-proxy"
    [trino]="trino"
    [firebird]="firebird"
    [dynamodb]="dynamodb"
    [mongodb]="mongodb mongodb-standalone"
    [redis]="redis valkey"
    [elasticsearch]="elasticsearch opensearch"
    [sqlite]=""
    [sshtunnel]=""
    [kerberos]=""
    [datacompare]="mysql mariadb sqlserver oracle"
    [convert]="mysql mariadb sqlserver oracle"
    [files]="mysql mariadb"
    [across]="mysql mariadb sqlserver oracle"
    [mcpserver]="sqlserver oracle mongodb redis valkey"
    [server]=""
)
declare -A older=(
    [postgres]="postgres-14 postgres-15 postgres-16 postgres-17 postgres-18 pgbouncer pgbouncer-prepared supavisor cockroachdb-n1 cockroachdb-n2 cockroachdb-n3"
    [mysql]="mysql-8-0 mariadb-10-6 mariadb-10-11 mariadb-11-4"
    [sqlserver]="sqlserver-2019 sqlserver-2022 ad-dc sqlserver-ad"
    [oracle]="oracle-21 oracle-18 oracle-elsewhere"
    [trino]="trino-access trino-kerberos trino-lb"
    [sshtunnel]="ssh-bastion ssh-target"
    [kerberos]="kdc-trust ad-dc"
    [datacompare]="postgres-14 postgres-15 postgres-16 postgres-17 postgres-18 mysql-8-0 mariadb-10-6 mariadb-10-11 mariadb-11-4 sqlserver-2019 sqlserver-2022 oracle-21 oracle-18"
    [convert]="postgres-14 postgres-15 postgres-16 postgres-17 postgres-18 mysql-8-0 mariadb-10-6 mariadb-10-11 mariadb-11-4 sqlserver-2019 sqlserver-2022 oracle-21 oracle-18"
    [files]="postgres-14 postgres-15 postgres-16 postgres-17 postgres-18 mysql-8-0 mariadb-10-6 mariadb-10-11 mariadb-11-4"
    [mongodb]="mongodb-tls mongodb-config mongodb-shard mongodb-shard1 mongodb-mongos"
    [elasticsearch]="elasticsearch-insecure opensearch-secure"
    [mcpserver]="oracle-21 oracle-18 pgbouncer pgbouncer-prepared supavisor trino-access"
)

every=false
if [ "${1:-}" = -a ]; then
    every=true
    shift
fi
read -ra engines <<< "${*//,/ }"
case " ${engines[*]} " in *" all "*) mapfile -t engines < <(printf '%s\n' "${!newest[@]}" | sort) ;; esac
for e in "${engines[@]}"; do
    [ -n "${newest[$e]+x}" ] || { echo "dev/db.sh: no engine $e; the engines are: $(printf '%s\n' "${!newest[@]}" | sort | tr '\n' ' ')" >&2; exit 2; }
done

known=" $base ${newest[*]} ${older[*]} "
for s in $(docker compose --profile '*' config --services); do
    case $known in *" $s "*) ;; *) echo "dev/db.sh: docker-compose.yml's $s is no engine's" >&2; exit 1 ;; esac
done

services=$base
for e in "${engines[@]}"; do
    services+=" ${newest[$e]}"
    if $every; then services+=" ${older[$e]:-}"; fi
done
# shellcheck disable=SC2086
docker compose up -d --wait $services

dev=.dev
# What these servers hold is made again by each suite, so none waits for the disk at a commit: together their small
# writes fill it, and then everything beside them is slow.
psql_init() {
    { printf 'ALTER SYSTEM SET %s = off;\n' fsync synchronous_commit full_page_writes; echo '\o /dev/null'; echo 'SELECT pg_reload_conf();'; echo '\o'; cat dev/postgres-init.sql; } |
        docker compose exec -T "$1" psql -q -U dbselect -d dbselect -v ON_ERROR_STOP=1
}
sqlcmd() { docker compose exec -T "$1" /opt/mssql-tools18/bin/sqlcmd -C -S localhost -U sa -P Dbselect-sa-1 -b "${@:2}"; }
# Oracle takes 200 processes, a connection each, which a few suites at once run out of (ORA-12516). More take a restart.
oracle_room() {
    docker compose exec -T "$1" sqlplus -S -L / as sysdba << 'EOF'
SET FEEDBACK OFF HEADING OFF PAGESIZE 0
WHENEVER SQLERROR EXIT FAILURE
SPOOL /tmp/room.sql
SELECT CASE WHEN TO_NUMBER(value) < 800 THEN 'ALTER SYSTEM SET processes = 800 SCOPE = SPFILE;' || CHR(10) || 'SHUTDOWN IMMEDIATE' || CHR(10) || 'STARTUP'
            ELSE '-- enough' END
FROM v$parameter WHERE name = 'processes';
SPOOL OFF
@/tmp/room.sql
EOF
}
oracle_init() {
    oracle_room "$1" > /dev/null
    { echo 'SET FEEDBACK OFF'; printf 'ALTER SYSTEM SET %s SCOPE = MEMORY;\n' 'commit_logging = batch' 'commit_wait = nowait'; sed "s/FREEPDB1/$2/" dev/oracle-init.sql; } |
        docker compose exec -T "$1" sqlplus -S -L / as sysdba
}
copy() {
    mkdir -p "$3"
    for f in "${@:4}"; do
        docker compose cp "$1:$2/$f" "$3/$f" 2> /dev/null || { echo "failed to copy $f from $1" >&2; return 1; }
    done
}

# up lists those of the services named that this run started.
up() {
    local s
    for s in "$@"; do case " $services " in *" $s "*) echo "$s" ;; esac; done
}

# The base: a fresh ticket in the KDC's cache, which goes to .dev/kerberos with the principal's keytab and the realm's
# krb5.conf; the test CA, with Trino's client certificate, its key, and its JWT, to .dev/tls.
init_base() {
    psql_init postgres
    docker compose exec -T kdc kinit -k -t /kerberos/dbselect.keytab -c /kerberos/dbselect.ccache dbselect@DBSELECT.TEST
    copy kdc /kerberos "$dev/kerberos" dbselect.keytab dbselect.ccache krb5.conf
    copy tls /tls "$dev/tls" ca.pem client.pem client.key trino.jwt
}
init_postgres() {
    local s
    for s in $(up postgres-14 postgres-15 postgres-16 postgres-17 postgres-18); do psql_init "$s"; done
    # The poolers' databases, each its own, so their suites run beside the server's.
    [ -n "$(up pgbouncer pgbouncer-prepared supavisor)" ] || return 0
    printf "SELECT 'CREATE DATABASE %s' WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = '%s')\\gexec\n" pooled pooled pooled_prepared pooled_prepared pooled_supavisor pooled_supavisor |
        docker compose exec -T postgres psql -q -U dbselect -d dbselect -v ON_ERROR_STOP=1
}
init_cockroachdb() {
    local s
    for s in $(up cockroachdb cockroachdb-n1); do docker compose exec -T "$s" ./cockroach sql --insecure < dev/cockroachdb-init.sql; done
    [ -n "$(up cockroachdb-tls)" ] || return 0
    cat dev/cockroachdb-init.sql dev/cockroachdb-tls-init.sql | docker compose exec -T cockroachdb-tls ./cockroach sql --certs-dir=certs
}
init_mysql() {
    local s
    for s in $(up mysql mariadb mysql-8-0 mariadb-10-6 mariadb-10-11 mariadb-11-4); do
        # shellcheck disable=SC2016
        docker compose exec -T "$s" sh -c 'MYSQL_PWD=${MYSQL_ROOT_PASSWORD:-$MARIADB_ROOT_PASSWORD} "$(command -v mariadb || command -v mysql)" -uroot -e "SET GLOBAL innodb_flush_log_at_trx_commit = 0, GLOBAL sync_binlog = 0"'
    done
}
# SQL Server's Windows login for alice, made again since the domain, provisioned anew, gave her a new SID; her keytab
# and a fresh ticket go to .dev/ad.
init_sqlserver() {
    local s
    for s in $(up sqlserver sqlserver-2019 sqlserver-2022); do sqlcmd "$s" -i /dev/stdin < dev/sqlserver-init.sql; done
    [ -n "$(up sqlserver-ad)" ] || return 0
    docker compose exec -T ad-dc kinit -k -t /ad/alice.keytab -c /ad/alice.ccache alice@AD.DBSELECT.TEST
    sqlcmd sqlserver-ad -Q "IF SUSER_ID(N'DBSELECT\alice') IS NOT NULL DROP LOGIN [DBSELECT\alice]; CREATE LOGIN [DBSELECT\alice] FROM WINDOWS"
    copy ad-dc /ad "$dev/ad" alice.keytab alice.ccache
}
# The client wallet and its tnsnames.ora go to .dev/oracle; the older versions are Express Edition, in XEPDB1.
init_oracle() {
    local s
    for s in $(up oracle-21 oracle-18); do oracle_init "$s" XEPDB1; done
    [ -n "$(up oracle)" ] || return 0
    oracle_init oracle FREEPDB1
    rm -rf "$dev/oracle" && docker compose cp oracle:/opt/oracle/tcps/client "$dev/oracle" 2> /dev/null || { echo "failed to copy the Oracle client wallet" >&2; return 1; }
}
init_clickhouse() {
    [ -n "$(up clickhouse)" ] || return 0
    docker compose exec -T clickhouse clickhouse-client --user dbselect_admin --password dbselect --multiquery < dev/clickhouse-init.sql
}
init_firebird() {
    [ -n "$(up firebird)" ] || return 0
    docker compose exec -T firebird isql -b -q -u SYSDBA -p dbselect-sysdba localhost:/var/lib/firebird/data/dbselect.fdb < dev/firebird-init.sql
}
# The SSH servers' client keys and known_hosts go to .dev/ssh, the keys 0600 as ssh reads them.
init_sshtunnel() {
    [ -n "$(up ssh-bastion)" ] || return 0
    copy ssh-bastion /ssh "$dev/ssh" id_rsa id_rsa_encrypted id_ed25519 known_hosts
    chmod 600 "$dev"/ssh/id_*
}
# A fresh ticket for dbselect@EAST.DBSELECT.TEST, the trust's client, goes to .dev/trust.
init_kerberos() {
    [ -n "$(up kdc-trust)" ] || return 0
    docker compose exec -T kdc-trust kinit -k -t /trust/dbselect.keytab -c /trust/dbselect.ccache dbselect@EAST.DBSELECT.TEST
    copy kdc-trust /trust "$dev/trust" dbselect.ccache
}
# OpenSearch's demo root CA goes to .dev/tls beside the test CA, so the suites' verify mode trusts opensearch-secure.
init_elasticsearch() {
    [ -n "$(up opensearch-secure)" ] || return 0
    mkdir -p "$dev/tls"
    docker compose cp opensearch-secure:/usr/share/opensearch/config/root-ca.pem "$dev/tls/opensearch-demo-ca.pem" 2> /dev/null || { echo "failed to copy OpenSearch's demo root CA" >&2; return 1; }
}

# Each init makes ready those of its servers that were started, beside the others: Oracle's sqlplus and SQL Server's
# sqlcmd take seconds each.
mkdir -p "$dev"
pids=()
for init in base postgres cockroachdb mysql sqlserver oracle clickhouse firebird sshtunnel kerberos elasticsearch; do
    "init_$init" & pids+=($!)
done
failed=0
for p in "${pids[@]}"; do wait "$p" || failed=1; done
exit $failed
