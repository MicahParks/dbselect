package parquetfile

import (
	"strings"
	"unicode/utf16"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Measures are what a column's values hold, for the type of a table's column that is made for them.
type Measures struct {
	kind dbselectv1.ParquetKind
	out  *dbselectv1.ParquetMeasures
}

func NewMeasures(c Column) *Measures {
	return &Measures{kind: c.Kind, out: &dbselectv1.ParquetMeasures{}}
}

func (m *Measures) Proto() *dbselectv1.ParquetMeasures { return m.out }

// Add counts one more value, which is not NULL.
func (m *Measures) Add(text string) {
	filled := m.out.GetFilled() + 1
	m.out.SetFilled(filled)
	length := uint64(len(text))
	if length > m.out.GetLength() {
		length = 0
		for _, r := range text {
			length += uint64(utf16.RuneLen(r)) //nolint:gosec // one or two
		}
		m.out.SetLength(max(m.out.GetLength(), length))
	}
	switch m.kind {
	case kindInteger:
		digits := strings.TrimPrefix(text, "-")
		m.out.SetWhole(max(m.out.GetWhole(), uint32(len(digits)))) //nolint:gosec // a few digits
		const most = "9223372036854775807"
		if len(digits) > len(most) || len(digits) == len(most) && digits > most && text[0] != '-' {
			m.out.SetWide(true)
		}
	case kindDouble:
		if strings.HasSuffix(text, "NaN") || strings.HasSuffix(text, "Infinity") {
			m.out.SetNotFinite(true)
		}
	case kindDate, kindTimestamp, kindInstant:
		digits, _, _ := strings.Cut(text, "-")
		year := int32(number(digits)) //nolint:gosec // a year's few digits
		if strings.HasSuffix(text, " BC") {
			year = 1 - year
		}
		if filled == 1 {
			m.out.SetFirstYear(year)
			m.out.SetLastYear(year)
		}
		m.out.SetFirstYear(min(m.out.GetFirstYear(), year))
		m.out.SetLastYear(max(m.out.GetLastYear(), year))
		m.second(text)
	case kindTime:
		m.second(text)
	}
}

func (m *Measures) second(text string) {
	_, part, _ := strings.Cut(text, ".")
	digits, _, _ := strings.Cut(part, " ")
	m.out.SetFraction(max(m.out.GetFraction(), uint32(len(digits)))) //nolint:gosec // nine at most
}

// Proto is the column as the page is told of it.
func (c Column) Proto() *dbselectv1.ParquetColumn {
	return dbselectv1.ParquetColumn_builder{
		Name:      proto.String(c.Name),
		Type:      proto.String(c.Type),
		Kind:      c.Kind.Enum(),
		Required:  proto.Bool(c.Required),
		Nested:    proto.Bool(c.Nested),
		Unknown:   proto.Bool(c.Unknown),
		Precision: proto.Uint32(uint32(c.Precision)), //nolint:gosec // maxDigits bounds it
		Scale:     proto.Uint32(uint32(c.Scale)),     //nolint:gosec // maxDigits bounds it
		Bits:      proto.Uint32(uint32(c.Bits)),      //nolint:gosec // 32 or 64
		Unsigned:  proto.Bool(c.Unsigned),
	}.Build()
}
