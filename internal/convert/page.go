package convert

import (
	"fmt"

	"github.com/MicahParks/dbselect/internal/engine"
)

// apart keeps what a table's row holds in its page under the engine's limit: a column that has to stay there whole is
// given the type that may be kept apart from it.
func (p *Plan) apart(t *Table, chosen func(*Table, *Column) bool) {
	if p.made.InPage == nil || p.oneEngine() {
		return
	}
	for {
		sum, widest, most := 0, (*Column)(nil), 0
		var to engine.ColumnType
		for _, c := range t.Columns {
			if c.Why != "" {
				continue
			}
			holds, _, _ := p.Target.DB.ColumnType(c.Type)
			bytes, apart := p.made.InPage(holds)
			if sum += bytes; bytes > most && apart.Kind != engine.KindNone && !c.Key && !c.keep && !chosen(t, c) {
				widest, most, to = c, bytes, apart
			}
		}
		switch {
		case sum <= p.made.PageBytes:
			return
		case widest == nil:
			t.problem("%s keeps no more than 8,126 bytes of a row together, and this many columns come to more: leave some of them out", title(p.Target.DB))
			return
		}
		widest.Suggested = p.made.Type(to, false)
		widest.Type = widest.Suggested
		widest.Notes = append(widest.Notes, fmt.Sprintf("%s keeps no more than 8,126 bytes of a row together: a column of this length may be kept apart.", title(p.Target.DB)))
	}
}
