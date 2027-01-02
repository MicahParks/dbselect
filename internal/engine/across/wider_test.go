package across

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// A range a server is asked for wider than the statement's says by how much: the plan shows the statement it is sent,
// whose bound is then another than the one written.
func TestWider(t *testing.T) {
	t.Parallel()
	r := &relation{
		source:  &source{Source: Source{Engine: dbselectv1.Engine_ENGINE_MYSQL}},
		dialect: engine.DataDialect{Dialect: engine.Dialect{Quote: func(parts ...string) string { return strings.Join(parts, ".") }}},
		columns: []column{{name: "day", of: 0, class: classDate}, {name: "at", of: 1, class: classMoment}, {name: "ratio", of: 2, class: classFloat}, {name: "n", of: 3, class: classNumber}},
		fields: []engine.DataColumn{
			{Name: "day", Type: engine.DataType{Kind: engine.KindDate}}, {Name: "at", Type: engine.DataType{Kind: engine.KindTimestamp}},
			{Name: "ratio", Type: engine.DataType{Kind: engine.KindFloat, Bits: 64}}, {Name: "n", Type: engine.DataType{Kind: engine.KindNumber}},
		},
	}
	for name, tt := range map[string]struct {
		column      int
		op          comparison
		value       value
		sent, wider string
	}{
		"a day":             {column: 0, op: greaterOrEqual, value: textValue([]byte("2026-09-01")), sent: "day >= 2026-08-31", wider: "a day"},
		"a day, both ways":  {column: 0, op: equal, value: textValue([]byte("2026-09-01 10:00:00")), sent: "day >= 2026-08-31 AND day <= 2026-09-02", wider: "a day"},
		"a moment":          {column: 1, op: less, value: textValue([]byte("2026-09-01 10:00:00")), sent: "at <= 2026-09-01 10:02:00", wider: "2 minutes"},
		"a float":           {column: 2, op: greater, value: integerValue(2), sent: "ratio >= 1.9999999980", wider: "a little"},
		"a whole number":    {column: 3, op: greater, value: integerValue(2), sent: "n > 2"},
		"no value":          {column: 0, op: notNull, sent: "day IS NOT NULL"},
		"a day of no month": {column: 0, op: greater, value: textValue([]byte("2026-13-01"))},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sent, wider := r.filter(tt.column, tt.op, tt.value)
			sql := ""
			if sent != nil {
				sql = sent(spelling{Dialect: r.dialect.Dialect, bind: func(v any) string { return v.(string) }})
			}
			if sql != tt.sent || wider != tt.wider {
				t.Errorf("it is sent %q, wider by %q", sql, wider)
			}
		})
	}
}
