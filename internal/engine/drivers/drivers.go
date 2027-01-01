// Package drivers is the one list of the engines a build opens.
package drivers

import (
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/access"
	"github.com/MicahParks/dbselect/internal/engine/clickhouse"
	"github.com/MicahParks/dbselect/internal/engine/dynamodb"
	"github.com/MicahParks/dbselect/internal/engine/elasticsearch"
	"github.com/MicahParks/dbselect/internal/engine/files"
	"github.com/MicahParks/dbselect/internal/engine/firebird"
	"github.com/MicahParks/dbselect/internal/engine/mongodb"
	"github.com/MicahParks/dbselect/internal/engine/mysql"
	"github.com/MicahParks/dbselect/internal/engine/oracle"
	"github.com/MicahParks/dbselect/internal/engine/postgres"
	"github.com/MicahParks/dbselect/internal/engine/redis"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/engine/sqlserver"
	"github.com/MicahParks/dbselect/internal/engine/trino"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// All is every engine, by the engine a request names. The server engines dial through tunnels.
func All(tunnels *sshtunnel.Tunnels) engine.Drivers {
	return engine.Drivers{
		dbselectv1.Engine_ENGINE_POSTGRESQL:    postgres.Driver{Tunnels: tunnels},
		dbselectv1.Engine_ENGINE_MYSQL:         mysql.Driver{Tunnels: tunnels},
		dbselectv1.Engine_ENGINE_SQLITE:        sqlite.Driver{Tunnels: tunnels},
		dbselectv1.Engine_ENGINE_SQLSERVER:     sqlserver.Driver{Tunnels: tunnels},
		dbselectv1.Engine_ENGINE_ORACLE:        oracle.Driver{Tunnels: tunnels},
		dbselectv1.Engine_ENGINE_CLICKHOUSE:    clickhouse.Driver{Tunnels: tunnels},
		dbselectv1.Engine_ENGINE_TRINO:         trino.Driver{Tunnels: tunnels},
		dbselectv1.Engine_ENGINE_FIREBIRD:      firebird.Driver{Tunnels: tunnels},
		dbselectv1.Engine_ENGINE_DYNAMODB:      dynamodb.Driver{Tunnels: tunnels},
		dbselectv1.Engine_ENGINE_ELASTICSEARCH: elasticsearch.Driver{Tunnels: tunnels},
		dbselectv1.Engine_ENGINE_MONGODB:       mongodb.Driver{Tunnels: tunnels},
		dbselectv1.Engine_ENGINE_REDIS:         redis.Driver{Tunnels: tunnels},
		dbselectv1.Engine_ENGINE_FILES:         files.Driver{},
		dbselectv1.Engine_ENGINE_ACCESS:        access.Driver{},
	}
}
