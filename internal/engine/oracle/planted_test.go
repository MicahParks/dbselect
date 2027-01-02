package oracle

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// ofOracle are names that Oracle finds in the session's current schema before it finds its own by their public synonyms:
// its dictionary's, its packages', and DUAL. A session's current schema may be another login's, by a logon trigger or an
// ALTER SESSION, so the app's own statements name SYS. A function of SQL's own is found first wherever it is called.
var ofOracle = regexp.MustCompile(`(?i)(?:^|[^\w$.:'#])(^(?:g?v\$|(?:all|dba|user|cdb|nls|session)_)\w+$|(?:(?:FROM|JOIN)\s+(?:(?:all|dba|user|cdb|nls|session)_\w+|dual|product_component_version|plan_table|g?v\$\w+))|(?:dbms|utl)_\w+\.\w+)`)

// forReaders are texts the customer is shown, not statements.
var forReaders = regexp.MustCompile(`^"(ANALYZE reads |DBMS_SCHEDULER\.RUN_JOB"$|V\$SQLSTATS"$)`)

func TestDictionaryNamesSYS(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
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
			if !ok || lit.Kind != token.STRING || forReaders.MatchString(lit.Value) {
				return true
			}
			for _, m := range ofOracle.FindAllStringSubmatch(strings.Trim(lit.Value, "\"`"), -1) {
				t.Errorf("%s: %q is another login's where the session's current schema is: name it as sys.…", fset.Position(lit.Pos()), m[1])
			}
			return true
		})
	}
}
