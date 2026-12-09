package elasticsearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// explainPrefix asks Elasticsearch's SQL for the plan it runs: a tree of its operators, each search an EsQueryExec
// of its index and the query DSL _sql/translate writes.
const explainPrefix = "EXPLAIN (PLAN EXECUTABLE) "

// execNode is a line of the plan's text that opens an operator: its depth, as spaces and a \_ before it, and its
// name, then its arguments in brackets, which a search's DSL carries over the lines after it.
var execNode = regexp.MustCompile(`^( *)(\\_)?([A-Z][A-Za-z]*)\[`)

func (d *DB) executablePlan(ctx context.Context, sql string) (*dbselectv1.Plan, error) {
	p, err := d.readAll(ctx, explainPrefix+sql, nil)
	if err != nil {
		var refused *httpError
		if errors.As(err, &refused) {
			refused.message = unprefixed(refused.message)
		}
		return nil, err
	}
	if len(p.rows) != 1 || len(p.rows[0]) != 1 {
		return nil, fmt.Errorf("%w: Elasticsearch explained the statement in %d rows", errSettings, len(p.rows))
	}
	text := textOf(p.rows[0][0]).GetText()
	root := treeOf(text)
	if root == nil {
		return nil, fmt.Errorf("%w: Elasticsearch's plan names no operator: %s", errSettings, text)
	}
	return dbselectv1.Plan_builder{Root: root, Raw: proto.String(text)}.Build(), nil
}

// unprefixed is a refusal's "line 1:N" moved back past the prefix, so it names the statement's own character.
func unprefixed(message string) string {
	return lineColumn.ReplaceAllStringFunc(message, func(m string) string {
		var line, col int
		if _, err := fmt.Sscanf(m, "line %d:%d", &line, &col); err != nil || line != 1 || col <= len(explainPrefix) {
			return m
		}
		return fmt.Sprintf("line 1:%d", col-len(explainPrefix))
	})
}

// treeOf reads the plan's text: each operator a node, a child's line deeper than its parent's, an EsQueryExec's
// arguments its index and its search, the rest an operator's detail.
func treeOf(text string) *dbselectv1.PlanNode {
	type open struct {
		node  *dbselectv1.PlanNode
		depth int
	}
	var stack []open
	var root *dbselectv1.PlanNode
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		m := execNode.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		depth := len(m[1]) + len(m[2])
		args := lines[i][len(m[0]):]
		for depthOf(args) > 0 && i+1 < len(lines) {
			i++
			args += "\n" + lines[i]
		}
		args = strings.TrimSuffix(strings.TrimSpace(args), "]")
		node := dbselectv1.PlanNode_builder{Operation: proto.String(m[3])}.Build()
		if index, search, ok := strings.Cut(args, ","); ok && m[3] == "EsQueryExec" {
			node.SetRelation(index)
			var dsl map[string]json.RawMessage
			if json.Unmarshal([]byte(search), &dsl) == nil {
				searchNode(node, dsl)
			}
		} else {
			node.SetDetail(args)
		}
		for len(stack) > 0 && stack[len(stack)-1].depth >= depth {
			stack = stack[:len(stack)-1]
		}
		if len(stack) == 0 {
			if root == nil {
				root = node
			}
		} else {
			parent := stack[len(stack)-1].node
			parent.SetChildren(append(parent.GetChildren(), node))
		}
		stack = append(stack, open{node: node, depth: depth})
	}
	return root
}

// depthOf is how many of the text's braces and brackets are still open, those inside a JSON string not counted.
func depthOf(s string) int {
	depth, quoted, escaped := 0, false, false
	for _, r := range s {
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case quoted:
		case r == '{' || r == '[':
			depth++
		case r == '}' || r == ']':
			depth--
		}
	}
	// The operator's own bracket opened before args began: its close is the last one.
	return depth + 1
}

// searchOrder is the order a search's parts are shown in, as a search reads them.
var searchOrder = []string{"query", "sort", "size", "fields", "_source", "track_total_hits", "aggregations"}

// searchNode gives a search's node its request, each part a property, its aggregations a child each.
func searchNode(node *dbselectv1.PlanNode, search map[string]json.RawMessage) {
	keys := make([]string, 0, len(search))
	for k := range search {
		keys = append(keys, k)
	}
	rank := func(k string) int {
		if i := slices.Index(searchOrder, k); i >= 0 {
			return i
		}
		return len(searchOrder)
	}
	slices.SortFunc(keys, func(a, b string) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	var props []*dbselectv1.PlanProperty
	for _, k := range keys {
		if k != "aggregations" {
			props = append(props, planProperty(k, search[k]))
			continue
		}
		var aggs map[string]json.RawMessage
		_ = json.Unmarshal(search[k], &aggs)
		names := make([]string, 0, len(aggs))
		for name := range aggs {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			node.SetChildren(append(node.GetChildren(), dbselectv1.PlanNode_builder{
				Operation:  proto.String("Aggregation"),
				Detail:     proto.String(name),
				Properties: []*dbselectv1.PlanProperty{planProperty("definition", aggs[name])},
			}.Build()))
		}
	}
	node.SetProperties(props)
}

func planProperty(name string, value json.RawMessage) *dbselectv1.PlanProperty {
	var b bytes.Buffer
	if json.Compact(&b, value) != nil {
		b.Write(value)
	}
	return dbselectv1.PlanProperty_builder{Name: proto.String(name), Value: proto.String(b.String())}.Build()
}

// explained is a node of OpenSearch's _explain: its operator, what it says of itself, and its inputs.
type explained struct {
	Name        string                     `json:"name"`
	Description map[string]json.RawMessage `json:"description"`
	Children    []explained                `json:"children"`
}

// indexName is the index an OpenSearch scan's request reads.
var indexName = regexp.MustCompile(`indexName=([^,)]+)`)

func (d *DB) openSearchPlan(ctx context.Context, sql string) (*dbselectv1.Plan, error) {
	var answer struct {
		Root explained `json:"root"`
	}
	var raw json.RawMessage
	if _, err := d.client.do(ctx, request{method: http.MethodPost, path: "/_plugins/_sql/_explain", body: map[string]string{"query": sql}}, &raw); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &answer); err != nil || answer.Root.Name == "" {
		return nil, fmt.Errorf("%w: OpenSearch explained the statement without its operators: %s", errSettings, string(raw))
	}
	var b bytes.Buffer
	_ = json.Indent(&b, raw, "", "  ")
	return dbselectv1.Plan_builder{Root: nodeOf(answer.Root), Raw: proto.String(b.String())}.Build(), nil
}

func nodeOf(e explained) *dbselectv1.PlanNode {
	keys := make([]string, 0, len(e.Description))
	for k := range e.Description {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	n := dbselectv1.PlanNode_builder{Operation: proto.String(e.Name)}.Build()
	var props []*dbselectv1.PlanProperty
	for _, k := range keys {
		text := textOf(e.Description[k]).GetText()
		if m := indexName.FindStringSubmatch(text); m != nil && k == "request" {
			n.SetRelation(m[1])
		}
		props = append(props, dbselectv1.PlanProperty_builder{Name: proto.String(k), Value: proto.String(text)}.Build())
	}
	n.SetProperties(props)
	children := make([]*dbselectv1.PlanNode, len(e.Children))
	for i, c := range e.Children {
		children[i] = nodeOf(c)
	}
	n.SetChildren(children)
	return n
}
