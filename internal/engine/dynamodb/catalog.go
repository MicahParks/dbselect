package dynamodb

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// sampleSize is how many items a table's attributes are inferred from.
	sampleSize = 100
	// describers is how many tables Catalog describes at once.
	describers = 8
)

// table is what dbSelect knows of one table: its description, and the attributes and their kinds a sample of its
// items holds, which grow as browsing reads more.
type table struct {
	name        string
	description *types.TableDescription
	ttl         string
	// partition and sort are the key's attributes, sort empty where the key is the partition key alone.
	partition, sort string

	mu sync.Mutex
	// kinds counts each attribute's kinds over the items read, by name.
	kinds map[string]map[string]int
}

func newTable(description *types.TableDescription) *table {
	t := &table{name: deref(description.TableName), description: description, kinds: map[string]map[string]int{}}
	for _, k := range description.KeySchema {
		switch k.KeyType {
		case types.KeyTypeHash:
			t.partition = deref(k.AttributeName)
		case types.KeyTypeRange:
			t.sort = deref(k.AttributeName)
		}
	}
	for _, a := range description.AttributeDefinitions {
		t.kinds[deref(a.AttributeName)] = map[string]int{string(a.AttributeType): 0}
	}
	return t
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// key is the table's key attributes, the partition key first.
func (t *table) key() []string {
	if t.sort == "" {
		return []string{t.partition}
	}
	return []string{t.partition, t.sort}
}

// read counts the kinds of each attribute of items.
func (t *table) read(items []map[string]types.AttributeValue) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, item := range items {
		for name, v := range item {
			kinds := t.kinds[name]
			if kinds == nil {
				kinds = map[string]int{}
				t.kinds[name] = kinds
			}
			kinds[kindOf(v)]++
		}
	}
}

// columns are the attributes in the grid's order, the key first and then the rest by name.
func (t *table) columns() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := t.key()
	rest := slices.DeleteFunc(slices.Sorted(maps.Keys(t.kinds)), func(name string) bool { return slices.Contains(key, name) })
	return append(slices.Clone(key), rest...)
}

// kindsOf are an attribute's kinds, the most items' first; a key attribute's is its definition's alone.
func (t *table) kindsOf(name string) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	counts := t.kinds[name]
	if slices.Contains(t.key(), name) {
		for _, a := range t.description.AttributeDefinitions {
			if deref(a.AttributeName) == name {
				return []string{string(a.AttributeType)}
			}
		}
	}
	return slices.SortedFunc(maps.Keys(counts), func(a, b string) int {
		return cmp.Or(cmp.Compare(counts[b], counts[a]), cmp.Compare(a, b))
	})
}

func (t *table) kindsIn(columns []string) [][]string {
	out := make([][]string, len(columns))
	for i, name := range columns {
		out[i] = t.kindsOf(name)
	}
	return out
}

// resultColumns are columns' headers, each typed by its kinds.
func (t *table) resultColumns(columns []string) []*dbselectv1.ResultColumn {
	out := make([]*dbselectv1.ResultColumn, len(columns))
	for i, name := range columns {
		kinds := t.kindsOf(name)
		out[i] = dbselectv1.ResultColumn_builder{
			Name:     proto.String(name),
			DataType: proto.String(typeName(kinds)),
			Category: categoryOf(kinds).Enum(),
		}.Build()
	}
	return out
}

// describe reads a table's description and samples its items, keeping both for Plan and the console; a table
// DynamoDB does not have is ErrRelationNotFound.
func (d *DB) describe(ctx context.Context, schema, name string) (*table, error) {
	if schema != d.info.Database {
		return nil, engine.ErrRelationNotFound
	}
	out, err := d.client.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: &name})
	if _, missing := errors.AsType[*types.ResourceNotFoundException](err); missing {
		return nil, engine.ErrRelationNotFound
	}
	if err != nil {
		return nil, err
	}
	t := newTable(out.Table)
	ttl, err := d.client.DescribeTimeToLive(ctx, &dynamodb.DescribeTimeToLiveInput{TableName: &name})
	if err != nil {
		return nil, err
	}
	if s := ttl.TimeToLiveDescription; s != nil && s.TimeToLiveStatus != types.TimeToLiveStatusDisabled {
		t.ttl = deref(s.AttributeName)
	}
	sample, err := d.client.ExecuteStatement(ctx, &dynamodb.ExecuteStatementInput{
		Statement: new("SELECT * FROM " + quote(name)),
		Limit:     new(int32(sampleSize)),
	})
	if err != nil {
		return nil, err
	}
	t.read(sample.Items)
	d.mu.Lock()
	d.tables[name] = t
	d.mu.Unlock()
	return t, nil
}

// table is the table as last described, described now where it never was.
func (d *DB) table(ctx context.Context, schema, name string) (*table, error) {
	d.mu.Lock()
	t, ok := d.tables[name]
	d.mu.Unlock()
	if ok && schema == d.info.Database {
		return t, nil
	}
	return d.describe(ctx, schema, name)
}

// known is a table described before, for a console's result, which describes nothing.
func (d *DB) known(name string) *table {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.tables[name]
}

// Catalog is the region's tables as one schema, named for the region, each described for its key and the
// attributes completion offers.
func (d *DB) Catalog(ctx context.Context, _ bool) ([]*dbselectv1.Schema, error) {
	var names []string
	paginator := dynamodb.NewListTablesPaginator(d.client, &dynamodb.ListTablesInput{})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		names = append(names, page.TableNames...)
	}
	relations := make([]*dbselectv1.Relation, len(names))
	errs := make([]error, len(names))
	work := make(chan int)
	var wg sync.WaitGroup
	for range min(describers, len(names)) {
		wg.Go(func() {
			for i := range work {
				relations[i], errs[i] = d.listed(ctx, names[i])
			}
		})
	}
	for i := range names {
		work <- i
	}
	close(work)
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return []*dbselectv1.Schema{dbselectv1.Schema_builder{
		Name:      proto.String(d.info.Database),
		Relations: relations,
	}.Build()}, nil
}

// listed is a table as the catalog lists it: its estimate and the attributes known, the sample's where it was
// browsed, else its key's and its indexes'.
func (d *DB) listed(ctx context.Context, name string) (*dbselectv1.Relation, error) {
	t := d.known(name)
	if t == nil {
		out, err := d.client.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: &name})
		if err != nil {
			return nil, err
		}
		t = newTable(out.Table)
	}
	return dbselectv1.Relation_builder{
		Name:          proto.String(name),
		Kind:          dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(),
		EstimatedRows: proto.Float64(float64(deref(t.description.ItemCount))),
		Columns:       t.columns(),
	}.Build(), nil
}

// Relation is a table's structure: its key as the primary key, its attributes inferred from a sample of its
// items, its secondary indexes, its TTL attribute, and its definition as the AWS CLI's create-table input.
func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	t, err := d.describe(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	desc := t.description
	var columns []*dbselectv1.ColumnDetails
	for i, column := range t.columns() {
		kinds := t.kindsOf(column)
		key := slices.Contains(t.key(), column)
		columns = append(columns, dbselectv1.ColumnDetails_builder{
			Name:       proto.String(column),
			Ordinal:    proto.Uint32(uint32(i + 1)),
			DataType:   proto.String(typeName(kinds)),
			Category:   categoryOf(kinds).Enum(),
			Nullable:   proto.Bool(!key),
			PrimaryKey: proto.Bool(key),
		}.Build())
	}
	definition, err := definitionOf(desc)
	if err != nil {
		return nil, err
	}
	keyText := "HASH " + quote(t.partition)
	if t.sort != "" {
		keyText += ", RANGE " + quote(t.sort)
	}
	return dbselectv1.RelationDetails_builder{
		Schema:        proto.String(schema),
		Name:          proto.String(name),
		Kind:          dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(),
		Comment:       proto.String(capacityOf(desc)),
		SizeBytes:     proto.Uint64(uint64(max(deref(desc.TableSizeBytes), 0))),
		EstimatedRows: proto.Float64(float64(deref(desc.ItemCount))),
		Columns:       columns,
		Constraints: []*dbselectv1.Constraint{dbselectv1.Constraint_builder{
			Name:       proto.String("key"),
			Kind:       dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY.Enum(),
			Columns:    t.key(),
			Definition: proto.String(keyText),
		}.Build()},
		Indexes:      indexesOf(desc),
		Definition:   proto.String(definition),
		PrimaryKey:   t.key(),
		RowKey:       t.key(),
		RowEdits:     dbselectv1.RowEdits_ROW_EDITS_ALL.Enum(),
		PartitionKey: proto.String(t.partition),
		SortingKey:   proto.String(t.sort),
		Ttl:          proto.String(t.ttl),
	}.Build(), nil
}

// capacityOf is a table's billing mode and class, as its comment.
func capacityOf(desc *types.TableDescription) string {
	words := "On-demand capacity"
	if s := desc.BillingModeSummary; s == nil || s.BillingMode != types.BillingModePayPerRequest {
		p := desc.ProvisionedThroughput
		words = fmt.Sprintf("Provisioned capacity: %d read and %d write units", deref(p.ReadCapacityUnits), deref(p.WriteCapacityUnits))
	}
	if s := desc.TableClassSummary; s != nil && s.TableClass != "" {
		words += ", table class " + string(s.TableClass)
	}
	return words
}

func indexesOf(desc *types.TableDescription) []*dbselectv1.Index {
	var out []*dbselectv1.Index
	add := func(method, name string, key []types.KeySchemaElement, projection *types.Projection, size *int64) {
		var columns, parts []string
		for _, k := range key {
			columns = append(columns, deref(k.AttributeName))
			parts = append(parts, string(k.KeyType)+" "+quote(deref(k.AttributeName)))
		}
		definition := method + " " + strings.Join(parts, ", ")
		if projection != nil {
			definition += ", projecting " + string(projection.ProjectionType)
			if len(projection.NonKeyAttributes) > 0 {
				definition += " " + strings.Join(projection.NonKeyAttributes, ", ")
			}
		}
		out = append(out, dbselectv1.Index_builder{
			Name:       proto.String(name),
			Definition: proto.String(definition),
			Method:     proto.String(method),
			Columns:    columns,
			SizeBytes:  proto.Uint64(uint64(max(deref(size), 0))),
		}.Build())
	}
	for _, g := range desc.GlobalSecondaryIndexes {
		add("GSI", deref(g.IndexName), g.KeySchema, g.Projection, g.IndexSizeBytes)
	}
	for _, l := range desc.LocalSecondaryIndexes {
		add("LSI", deref(l.IndexName), l.KeySchema, l.Projection, l.IndexSizeBytes)
	}
	return out
}

// createTable is the AWS CLI's create-table input, in its order, that would make the table again.
type createTable struct {
	TableName              string                      `json:"TableName"`
	AttributeDefinitions   []types.AttributeDefinition `json:"AttributeDefinitions"`
	KeySchema              []types.KeySchemaElement    `json:"KeySchema"`
	BillingMode            types.BillingMode           `json:"BillingMode"`
	ProvisionedThroughput  *throughput                 `json:"ProvisionedThroughput,omitempty"`
	GlobalSecondaryIndexes []secondaryIndex            `json:"GlobalSecondaryIndexes,omitempty"`
	LocalSecondaryIndexes  []secondaryIndex            `json:"LocalSecondaryIndexes,omitempty"`
	StreamSpecification    *types.StreamSpecification  `json:"StreamSpecification,omitempty"`
	TableClass             types.TableClass            `json:"TableClass,omitempty"`
	DeletionProtection     *bool                       `json:"DeletionProtectionEnabled,omitempty"`
}

type throughput struct {
	ReadCapacityUnits  int64 `json:"ReadCapacityUnits"`
	WriteCapacityUnits int64 `json:"WriteCapacityUnits"`
}

type secondaryIndex struct {
	IndexName             string                   `json:"IndexName"`
	KeySchema             []types.KeySchemaElement `json:"KeySchema"`
	Projection            *types.Projection        `json:"Projection,omitempty"`
	ProvisionedThroughput *throughput              `json:"ProvisionedThroughput,omitempty"`
}

func throughputOf(p *types.ProvisionedThroughputDescription, mode types.BillingMode) *throughput {
	if p == nil || mode == types.BillingModePayPerRequest {
		return nil
	}
	return &throughput{ReadCapacityUnits: deref(p.ReadCapacityUnits), WriteCapacityUnits: deref(p.WriteCapacityUnits)}
}

// definitionOf is the table as the create-table input that makes it, indented.
func definitionOf(desc *types.TableDescription) (string, error) {
	mode := types.BillingModeProvisioned
	if s := desc.BillingModeSummary; s != nil && s.BillingMode != "" {
		mode = s.BillingMode
	}
	c := createTable{
		TableName:             deref(desc.TableName),
		AttributeDefinitions:  desc.AttributeDefinitions,
		KeySchema:             desc.KeySchema,
		BillingMode:           mode,
		ProvisionedThroughput: throughputOf(desc.ProvisionedThroughput, mode),
		StreamSpecification:   desc.StreamSpecification,
		DeletionProtection:    desc.DeletionProtectionEnabled,
	}
	if s := desc.TableClassSummary; s != nil {
		c.TableClass = s.TableClass
	}
	for _, g := range desc.GlobalSecondaryIndexes {
		c.GlobalSecondaryIndexes = append(c.GlobalSecondaryIndexes, secondaryIndex{
			IndexName:             deref(g.IndexName),
			KeySchema:             g.KeySchema,
			Projection:            g.Projection,
			ProvisionedThroughput: throughputOf(g.ProvisionedThroughput, mode),
		})
	}
	for _, l := range desc.LocalSecondaryIndexes {
		c.LocalSecondaryIndexes = append(c.LocalSecondaryIndexes, secondaryIndex{
			IndexName:  deref(l.IndexName),
			KeySchema:  l.KeySchema,
			Projection: l.Projection,
		})
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}
