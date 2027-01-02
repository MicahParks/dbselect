package postgres

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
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

// known returns what the cache has of the types, and those it has not seen.
func (c *typeCache) known(oids []uint32) (known map[uint32]typeInfo, missing []uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	known = make(map[uint32]typeInfo, len(oids))
	for _, oid := range oids {
		if info, ok := c.byOID[oid]; ok {
			known[oid] = info
		} else if !slices.Contains(missing, oid) {
			missing = append(missing, oid)
		}
	}
	return known, missing
}

func (c *typeCache) keep(found map[uint32]typeInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byOID == nil {
		c.byOID = make(map[uint32]typeInfo, len(found))
	}
	maps.Copy(c.byOID, found)
}

// typesOn is the types of these OIDs, asked for on pc where the cache lacks one. pc runs nothing else.
func (d *DB) typesOn(ctx context.Context, pc *pgconn.PgConn, oids []uint32) (map[uint32]typeInfo, error) {
	types, missing := d.types.known(oids)
	if len(missing) == 0 {
		return types, nil
	}
	list := make([]string, len(missing))
	for i, oid := range missing {
		list[i] = strconv.FormatUint(uint64(oid), 10)
	}
	rows, err := d.askRaw(ctx, pc, typesSQL, []byte("{"+strings.Join(list, ",")+"}"))
	if err != nil {
		return nil, fmt.Errorf("failed to look up column types: %w", err)
	}
	found := make(map[uint32]typeInfo, len(rows))
	for _, row := range rows {
		oid, err := strconv.ParseUint(string(row[0]), 10, 32)
		if err != nil {
			return nil, fmt.Errorf("failed to read a column type: %w", err)
		}
		found[uint32(oid)] = typeInfo{name: string(row[1]), category: category(string(row[2]), string(row[3]))}
	}
	d.types.keep(found)
	maps.Copy(types, found)
	return types, nil
}

// typesBeside is the types of a result a console is still reading, whose connection takes no other statement: a
// connection of the pool is asked, of which a console holds none. A database opened on one connection has none beside
// it, and describeTypes has asked.
func (d *DB) typesBeside(ctx context.Context, oids []uint32) (map[uint32]typeInfo, error) {
	types, missing := d.types.known(oids)
	if len(missing) == 0 || d.params.OneConnection {
		return types, nil
	}
	if engine.CommitsOf(ctx) != engine.CommitsNothing {
		// A cancel does not take the answer of what may have been committed for want of a type's name.
		var done context.CancelFunc
		ctx, done = context.WithTimeout(context.WithoutCancel(ctx), cancelFor)
		defer done()
	}
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to look up column types: %w", err)
	}
	defer conn.Release()
	return d.typesOn(ctx, conn.Conn().PgConn(), oids)
}

// describeTypes looks up the types of the columns sql returns on pc itself, before it runs there: a database opened
// on one connection has none beside it to ask.
func (d *DB) describeTypes(ctx context.Context, pc *pgconn.PgConn, sql string, args arguments) error {
	described, err := pc.Prepare(ctx, "", sql, args.types)
	if err != nil {
		return err
	}
	_, err = d.typesOn(ctx, pc, oidsOf(described.Fields))
	return err
}

func oidsOf(fds []pgconn.FieldDescription) []uint32 {
	oids := make([]uint32, len(fds))
	for i, fd := range fds {
		oids[i] = fd.DataTypeOID
	}
	return oids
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

// columnsBeside are a result's columns while it is still read, as typesBeside finds their types.
func (d *DB) columnsBeside(ctx context.Context, fds []pgconn.FieldDescription) ([]*dbselectv1.ResultColumn, error) {
	types, err := d.typesBeside(ctx, oidsOf(fds))
	if err != nil {
		return nil, err
	}
	return columnsOf(fds, types), nil
}

func columnsOf(fds []pgconn.FieldDescription, types map[uint32]typeInfo) []*dbselectv1.ResultColumn {
	columns := make([]*dbselectv1.ResultColumn, len(fds))
	for i, fd := range fds {
		info, ok := types[fd.DataTypeOID]
		if !ok {
			info = typeInfo{name: fmt.Sprintf("oid %d", fd.DataTypeOID), category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER}
		}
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
	return columns
}
