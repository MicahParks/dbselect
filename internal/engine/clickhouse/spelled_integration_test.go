package clickhouse

import (
	"database/sql"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var called = regexp.MustCompile(`\b([A-Za-z]\w*)\(`)

// TestFunctionsSpelled holds each function in the package's own SQL to the server's spelling. COUNT finds count where
// no login made a function named COUNT, and that one where a login did.
func TestFunctionsSpelled(t *testing.T) {
	db := open(t, "clickhouse")
	known, folded := make(map[string]bool), make(map[string]string)
	// A type such as Array( has a function's name in another case.
	if err := db.each(t.Context(), "SELECT name FROM system.functions WHERE origin = 'System' UNION ALL SELECT name FROM system.data_type_families", nil, func(rows *sql.Rows) error {
		var name string
		err := rows.Scan(&name)
		known[name] = true
		if lower := strings.ToLower(name); folded[lower] == "" || name == lower {
			folded[lower] = name
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			for _, m := range called.FindAllStringSubmatch(lit.Value, -1) {
				if name := folded[strings.ToLower(m[1])]; name != "" {
					checked++
					if !known[m[1]] {
						t.Errorf("%s: %s( is spelled %s( by the server", fset.Position(lit.Pos()), m[1], name)
					}
				}
			}
			return true
		})
	}
	if checked == 0 {
		t.Error("no function was found")
	}
}
