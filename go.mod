module github.com/MicahParks/dbselect

go 1.27.5

// SQL Server 2017 makes itself a certificate whose serial number may be negative.
godebug x509negativeserial=1

require (
	connectrpc.com/connect/v2 v2.1.0
	github.com/ClickHouse/ch-go v0.76.0
	github.com/ClickHouse/clickhouse-go/v2 v2.52.0
	github.com/Microsoft/go-winio v0.6.4
	github.com/andybalholm/brotli v1.3.0
	github.com/aws/aws-sdk-go-v2 v1.49.1
	github.com/aws/aws-sdk-go-v2/config v1.33.28
	github.com/aws/aws-sdk-go-v2/credentials v1.21.9
	github.com/aws/aws-sdk-go-v2/feature/ec2/imds v1.20.13
	github.com/aws/aws-sdk-go-v2/service/dynamodb v1.74.5
	github.com/aws/smithy-go v1.29.0
	github.com/go-sql-driver/mysql v1.11.0
	github.com/godbus/dbus/v5 v5.2.4
	github.com/golang-sql/sqlexp v0.1.0
	github.com/google/uuid v1.6.0
	github.com/jackc/pgx/v5 v5.13.0
	github.com/jcmturner/gofork v1.7.6
	github.com/jcmturner/gokrb5/v8 v8.4.4
	github.com/kevinburke/ssh_config v1.6.0
	github.com/klauspost/compress v1.21.0
	github.com/microsoft/go-mssqldb v1.12.0
	github.com/modelcontextprotocol/go-sdk v1.9.1
	github.com/nakagami/firebirdsql v0.9.25
	github.com/parquet-go/parquet-go v0.34.2
	github.com/paulmach/orb v0.14.0
	github.com/redis/go-redis/v9 v9.24.1
	github.com/shopspring/decimal v1.6.0
	github.com/sijms/go-ora/v3 v3.0.1
	github.com/trinodb/trino-go-client v1.6.0
	github.com/zalando/go-keyring v0.2.8
	go.mongodb.org/mongo-driver/v2 v2.10.1
	golang.org/x/crypto v0.61.0
	golang.org/x/mod v0.44.0
	golang.org/x/net v0.64.0
	golang.org/x/sync v0.25.0
	golang.org/x/sys v0.51.0
	golang.org/x/text v0.45.0
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261208174415-ec42e8b014cb
	google.golang.org/protobuf v1.36.12
	modernc.org/libc v1.80.1
	modernc.org/sqlite v1.64.0
	zombiezen.com/go/sqlite v1.4.2
)

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.16 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.16 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.5.16 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.28 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/endpoint-discovery v1.13.16 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.14.16 // indirect
	github.com/aws/aws-sdk-go-v2/service/signin v1.14.4 // indirect
	github.com/aws/aws-sdk-go-v2/service/sso v1.39.9 // indirect
	github.com/aws/aws-sdk-go-v2/service/ssooidc v1.44.9 // indirect
	github.com/aws/aws-sdk-go-v2/service/sts v1.55.1 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/danieljoos/wincred v1.2.3 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/go-faster/city v1.0.1 // indirect
	github.com/go-faster/errors v0.8.0 // indirect
	github.com/golang-sql/civil v0.0.0-20220223132316-b832511892a9 // indirect
	github.com/google/jsonschema-go v0.4.4 // indirect
	github.com/hashicorp/go-uuid v1.0.4 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/jcmturner/aescts/v2 v2.0.0 // indirect
	github.com/jcmturner/dnsutils/v2 v2.0.0 // indirect
	github.com/jcmturner/goidentity/v6 v6.0.1 // indirect
	github.com/jcmturner/rpc/v2 v2.0.3 // indirect
	github.com/kardianos/osext v0.0.0-20190222173326-2bc1f35cddc0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/nakagami/chacha20 v0.1.0 // indirect
	github.com/ncruces/go-strftime v1.2.0 // indirect
	github.com/parquet-go/bitpack v1.1.1 // indirect
	github.com/parquet-go/jsonlite v1.5.7 // indirect
	github.com/pierrec/lz4/v4 v4.1.35 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/segmentio/asm v1.2.1 // indirect
	github.com/segmentio/encoding v0.5.4 // indirect
	github.com/stretchr/objx v0.5.3 // indirect
	github.com/twpayne/go-geom v1.6.1 // indirect
	github.com/xdg-go/scram v1.4.0 // indirect
	github.com/xdg-go/stringprep v1.0.5 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	github.com/youmark/pkcs8 v0.0.0-20240726163527-a2c0da244d78 // indirect
	gitlab.com/nyarla/go-crypt v0.0.0-20160106005555-d9a5dc2b789b // indirect
	go.opentelemetry.io/otel v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/oauth2 v0.38.0 // indirect
	golang.org/x/time v0.16.0 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)

tool (
	connectrpc.com/connect/v2/cmd/protoc-gen-connect-go
	google.golang.org/protobuf/cmd/protoc-gen-go
)

replace github.com/sijms/go-ora/v3 => github.com/MicahParks/go-ora/v3 v3.0.2-0.20270102081827-0500c0740802

replace github.com/ClickHouse/clickhouse-go/v2 => github.com/MicahParks/clickhouse-go/v2 v2.51.1-0.20261211162517-68a556173a50

ignore (
	./desktop
	./docs
	./e2e
	./frontend
)

replace github.com/microsoft/go-mssqldb => github.com/MicahParks/go-mssqldb v1.12.1-0.20270102075317-dd90322b1f3e
