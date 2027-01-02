package postgres

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// raw are the functions that send SQL past asking, and so by the session's own search_path, each with what keeps another
// login's operators, functions, and types out of it.
var raw = map[string]string{
	"DB.askRaw":      "sends what sendAsked does, and CockroachDB's, which has no operator but its own",
	"DB.ask":         "CockroachDB's alone",
	"sendAsked":      "sets the path",
	"DB.briefly":     exactly,
	"DB.planning":    exactly,
	"DB.readAll":     exactly,
	"DB.call":        "fetches from a cursor by its name",
	"console.end":    noName,
	"readViews":      exactly,
	"dataConn.again": noName, "dataConn.Commit": noName, "PostgreSQL.dataConn": noName, "PostgreSQL.RunRoutine": noName,
	"PostgreSQL.PlanRemake": "reads the path as the session has it, and names what it calls exactly",

	"cascadeConn.Count": byDialect, "cascadeConn.Exec": byDialect, "cascadeConn.Texts": byDialect,
	"dataConn.ReadData": byDialect, "dataConn.ExecData": byDialect,
	"DB.BeginImport": byDialect, "importer.Insert": byDialect, "importer.ask": byDialect, "dataConn.copyInto": byDialect,

	"DB.ApplyDDL": theirs, "remaking.apply": theirs, "PostgreSQL.planRemake": theirs, "one": theirs, "assessing.typeOf": theirs, "assessing.volatile": theirs,
	"DB.runStatement": theirs, "DB.commitTyped": theirs, "DB.runReadOnly": theirs, "DB.readLimited": theirs, "DB.explain": theirs, "explain": theirs, "DB.copyIn": theirs, "DB.describeTypes": theirs,

	"DB.cockroachApplyDDL": "CockroachDB's alone", "DB.cockroachBack": "CockroachDB's alone", "DB.cockroachOwed": "CockroachDB's alone", "DB.cockroachCancel": "CockroachDB's alone", "DB.begin": "CockroachDB's alone",
}

const (
	exactly   = "names each by its schema"
	byDialect = "is written with dialect, whose Builtin names each by its schema"
	noName    = "calls nothing and compares nothing"
	theirs    = "what the customer wrote, which their own path resolves"
)

var namesColumns = regexp.MustCompile(`(\)|\]|\bAS|\bORDINALITY|\bRECURSIVE)\s+$`)

var bareCall = regexp.MustCompile(`(?:^|[^.\w"$%])([a-z][a-z0-9_]*)\(`)

// sources are the package's files, but for the debugger's, whose statements TestDebugPlanted tests.
func sources(t *testing.T) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset, out := token.NewFileSet(), map[string]*ast.File{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") || strings.HasPrefix(file, "debug") {
			continue
		}
		if out[file], err = parser.ParseFile(fset, file, nil, parser.SkipObjectResolution); err != nil {
			t.Fatal(err)
		}
	}
	return fset, out
}

// A function without its schema is another login's where the path has that one's schema first, or its arguments fit
// better, and CockroachDB refuses one that two schemas have.
func TestFunctionsNameTheirSchema(t *testing.T) {
	fset, files := sources(t)
	says := regexp.MustCompile(`\b(SELECT|FROM|WHERE|JOIN|RETURNING|EXPLAIN)\b`)
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, _ := strconv.Unquote(lit.Value)
			if !says.MatchString(text) {
				return true
			}
			for _, m := range bareCall.FindAllStringSubmatchIndex(text, -1) {
				name := text[m[2]:m[3]]
				// An alias or a CTE gives its columns' names so, and the last is a remedy the customer is shown.
				if namesColumns.MatchString(text[:m[2]]) || strings.HasPrefix(strings.TrimSpace(text), "WITH") && regexp.MustCompile(`\b`+name+`\([^()]*\) AS \(`).MatchString(text) || name == "pg_reload_conf" {
					continue
				}
				t.Errorf("%s: %s( is called without its schema", fset.Position(lit.Pos()), name)
			}
			return true
		})
	}
}

// A statement goes through a pool or a transaction of asking's, or through a function that raw names.
func TestStatementsAreAsked(t *testing.T) {
	sends := []string{"Exec", "ExecParams", "ExecPrepared", "ExecStatement", "Prepare", "SendParse", "SendQuery", "SendQueryParams", "SendBatch", "CopyFrom"}
	past := regexp.MustCompile(`(\bconn|Conn\(\)|\.Pool)$`)
	fset, files := sources(t)
	found := map[string]token.Position{}
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil {
				of := fn.Recv.List[0].Type
				if star, ok := of.(*ast.StarExpr); ok {
					of = star.X
				}
				name = of.(*ast.Ident).Name + "." + name
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				var on bytes.Buffer
				if called, ok := call.Fun.(*ast.Ident); ok && called.Name == "each" {
					if _ = printer.Fprint(&on, fset, call.Args[1]); past.MatchString(on.String()) {
						found[name] = fset.Position(call.Pos())
					}
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				_ = printer.Fprint(&on, fset, selector.X)
				query := selector.Sel.Name == "Query" || selector.Sel.Name == "QueryRow"
				if slices.Contains(sends, selector.Sel.Name) || query && past.MatchString(on.String()) {
					found[name] = fset.Position(call.Pos())
				}
				return true
			})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		if _, ok := raw[name]; !ok {
			t.Errorf("%s: %s sends SQL by the session's search_path, where another login may have planted an operator or a function: use d.pool.Query or a transaction's, or name each by its schema and add it to raw", found[name], name)
		}
		delete(raw, name)
	}
	for name := range raw {
		t.Errorf("%s sends no SQL past asking", name)
	}
}
