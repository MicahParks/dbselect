package mysql

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestExpression has the information_schema's text of an expression beside what SHOW CREATE TABLE writes for it.
func TestExpression(t *testing.T) {
	for name, tt := range map[string]struct {
		engine     dbselectv1.Engine
		text, want string
	}{
		"no text":                       {dbselectv1.Engine_ENGINE_MYSQL, "(`qty` >= 0)", "(`qty` >= 0)"},
		"a text":                        {dbselectv1.Engine_ENGINE_MYSQL, `(_utf8mb4\'a\',_utf8mb4\'b\')`, `(_utf8mb4'a',_utf8mb4'b')`},
		"a quote, a backslash, a break": {dbselectv1.Engine_ENGINE_MYSQL, `_latin1\'it\\\'s\',_latin1\'b\\\\n"x"\',_latin1\'new\\nline\'`, `_latin1'it\'s',_latin1'b\\n"x"',_latin1'new\nline'`},
		"MariaDB writes it as SQL":      {dbselectv1.Engine_ENGINE_MARIADB, `('a','it\'s','b\\n"x"')`, `('a','it\'s','b\\n"x"')`},
	} {
		t.Run(name, func(t *testing.T) {
			d := &DB{info: engine.Info{Engine: tt.engine}}
			if got := d.expression(tt.text); got != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
}
