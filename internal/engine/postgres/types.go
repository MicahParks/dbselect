package postgres

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

type typeInfo struct {
	name     string
	category dbselectv1.TypeCategory
}

type typeCache struct {
	mu    sync.Mutex
	byOID map[uint32]typeInfo
}

const typesSQL = `
SELECT t.oid, pg_catalog.format_type(t.oid, NULL), t.typcategory::text, t.typname
FROM pg_catalog.pg_type t
WHERE t.oid = ANY($1::oid[])`

// resolveTypes returns names and categories for the given type OIDs, querying the pool for any it has
// not seen before.
func (d *DB) resolveTypes(ctx context.Context, oids []uint32) (map[uint32]typeInfo, error) {
	d.types.mu.Lock()
	defer d.types.mu.Unlock()
	if d.types.byOID == nil {
		d.types.byOID = make(map[uint32]typeInfo)
	}
	var missing []uint32
	for _, oid := range oids {
		if _, ok := d.types.byOID[oid]; !ok {
			missing = append(missing, oid)
		}
	}
	if len(missing) > 0 && !d.params.OneConnection {
		rows, err := d.pool.Query(ctx, typesSQL, missing)
		if err != nil {
			return nil, fmt.Errorf("failed to look up column types: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var oid uint32
			var formatted, typcategory, typname string
			if err := rows.Scan(&oid, &formatted, &typcategory, &typname); err != nil {
				return nil, fmt.Errorf("failed to scan column types: %w", err)
			}
			d.types.byOID[oid] = typeInfo{name: formatted, category: category(typcategory, typname)}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("failed to look up column types: %w", err)
		}
	}
	out := make(map[uint32]typeInfo, len(oids))
	for _, oid := range oids {
		info, ok := d.types.byOID[oid]
		if !ok {
			info = typeInfo{name: fmt.Sprintf("oid %d", oid), category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER}
		}
		out[oid] = info
	}
	return out, nil
}

// describeTypes looks up the types of the columns sql returns on pc itself, before it runs there: a database opened
// on one connection has none beside it to ask.
func (d *DB) describeTypes(ctx context.Context, pc *pgconn.PgConn, sql string, args arguments) error {
	described, err := pc.Prepare(ctx, "", sql, args.types)
	if err != nil {
		return err
	}
	oids := make([]string, len(described.Fields))
	for i, f := range described.Fields {
		oids[i] = strconv.FormatUint(uint64(f.DataTypeOID), 10)
	}
	types := pc.ExecParams(ctx, typesSQL, [][]byte{[]byte("{" + strings.Join(oids, ",") + "}")}, nil, nil, nil).Read()
	if types.Err != nil {
		return fmt.Errorf("failed to look up column types: %w", types.Err)
	}
	d.types.mu.Lock()
	defer d.types.mu.Unlock()
	d.types.byOID = make(map[uint32]typeInfo, len(types.Rows))
	for _, row := range types.Rows {
		oid, err := strconv.ParseUint(string(row[0]), 10, 32)
		if err != nil {
			return fmt.Errorf("failed to read a column type: %w", err)
		}
		d.types.byOID[uint32(oid)] = typeInfo{name: string(row[1]), category: category(string(row[2]), string(row[3]))}
	}
	return nil
}

func category(typcategory, typname string) dbselectv1.TypeCategory {
	switch typname {
	case "json", "jsonb":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_JSON
	case "uuid":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_UUID
	case "bytea":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY
	}
	switch typcategory {
	case "S":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
	case "N":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
	case "B":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL
	case "D":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME
	case "A":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_ARRAY
	case "E":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
}

func (d *DB) columnsFor(ctx context.Context, fds []pgconn.FieldDescription) ([]*dbselectv1.ResultColumn, error) {
	oids := make([]uint32, len(fds))
	for i, fd := range fds {
		oids[i] = fd.DataTypeOID
	}
	types, err := d.resolveTypes(ctx, oids)
	if err != nil {
		return nil, err
	}
	columns := make([]*dbselectv1.ResultColumn, len(fds))
	for i, fd := range fds {
		info := types[fd.DataTypeOID]
		columns[i] = dbselectv1.ResultColumn_builder{
			Name:     proto.String(fd.Name),
			DataType: proto.String(info.name),
			Category: info.category.Enum(),
		}.Build()
		// A numeric's modifier is its precision and its scale, four more than they are, and -1 where it has none.
		if size := fd.TypeModifier - 4; fd.DataTypeOID == pgtype.NumericOID && size >= 0 && size&0xffff <= size>>16 {
			columns[i].SetPrecision(uint32(size >> 16))
			columns[i].SetScale(uint32(size & 0xffff))
		}
	}
	return columns, nil
}
