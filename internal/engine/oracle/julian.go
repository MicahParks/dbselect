package oracle

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"time"

	goora "github.com/sijms/go-ora/v3"
	"github.com/sijms/go-ora/v3/parameter_coder"
	oratypes "github.com/sijms/go-ora/v3/types"
)

// lastJulian is the last year Oracle counts by the Julian calendar, to 4 October 1582. It has a leap day in 1500, 1400,
// and 1300, which Go's calendar has not.
const lastJulian = 1582

// dateCoder reads a date or a timestamp as go-ora does, but for one on or about such a leap day, which a time.Time
// cannot hold and would make 1 March: that is Oracle's own text.
type dateCoder struct{ parameter_coder.DateParameter }

// dateCoderKey is a Go type no parameter is sent as: go-ora takes a coder for one beside each Oracle type.
type dateCoderKey struct{}

// readJulian has db's connections read dates with dateCoder. It comes before the first of them opens.
func readJulian(db *sql.DB) error {
	for t, most := range map[uint16]int64{
		oratypes.DATE: oratypes.MaxLenTimeStamp, oratypes.TIMESTAMP: oratypes.MaxLenTimeStamp,
		oratypes.TIMESTAMPTZ: oratypes.MaxLenTimeStampTZ, oratypes.TimeStampDTY: oratypes.MaxLenTimeStampTZ, oratypes.TimeStampTZ_DTY: oratypes.MaxLenTimeStampTZ,
		oratypes.TimeStampLTZ: oratypes.MaxLenTimeStampTZ, oratypes.TimeStampLTZ_DTY: oratypes.MaxLenTimeStampTZ,
	} {
		coder := &dateCoder{parameter_coder.DateParameter{BasicParameter: parameter_coder.BasicParameter{DataType: t, MaxLen: most}}}
		if err := goora.AddParameterCoder(db, reflect.TypeFor[dateCoderKey](), t, coder); err != nil {
			return fmt.Errorf("failed to set how go-ora reads a date: %w", err)
		}
	}
	return nil
}

func (c *dateCoder) Copy() parameter_coder.OracleParameterCoder {
	out := *c
	return &out
}

func (c *dateCoder) Decode(conn parameter_coder.IConnection) (any, error) {
	v, err := c.DateParameter.Decode(conn)
	if at, ok := v.(time.Time); ok && err == nil {
		return julian(inRegion(at, c.BValue), c.BValue), nil
	}
	return v, err
}

// julian is at, which go-ora read from sent, or the text of a 29 February that no time.Time holds. sent is the
// century, the year, the month, the day, and the time, then a fraction and a zone where the type has them. A time with a
// zone is sent in UTC, so its own day may be another.
func julian(at time.Time, sent []byte) any {
	year, month, day := (int(sent[0])-100)*100+int(sent[1])-100, int(sent[2]), int(sent[3])
	if year > lastJulian || year%100 != 0 || year%400 == 0 || (month != 2 || day < 28) && (month != 3 || day > 1) {
		return at
	}
	// The days are counted from 28 February.
	since := day - 28
	if month == 3 {
		since = 2
	}
	clock := time.Duration(since)*24*time.Hour + time.Duration(sent[4]-1)*time.Hour + time.Duration(sent[5]-1)*time.Minute + time.Duration(sent[6]-1)*time.Second
	zoned := len(sent) > 12
	if zoned {
		region := sent[11]&0x80 != 0
		if local := region && sent[12]&1 != 0 || !region && sent[11]&0x40 != 0; !local {
			_, offset := at.Zone()
			clock += time.Duration(offset) * time.Second
		}
	}
	since = 0
	for ; clock < 0; clock += 24 * time.Hour {
		since--
	}
	for ; clock >= 24*time.Hour; clock -= 24 * time.Hour {
		since++
	}
	// Go's 1 March comes a day sooner.
	in := func(day int) time.Time {
		return time.Date(year, time.February, day, int(clock/time.Hour), int(clock/time.Minute%60), int(clock/time.Second%60), at.Nanosecond(), at.Location())
	}
	switch {
	case since < 1:
		return in(28 + since)
	case since > 1:
		return in(27 + since)
	}
	typeName := "TIMESTAMP"
	switch {
	case zoned:
		typeName = "TIMESTAMP WITH TIME ZONE"
	case len(sent) <= int(oratypes.MaxLenDate):
		typeName = "DATE"
	}
	return strings.Replace(formatTime(in(28), typeName), "-02-28 ", "-02-29 ", 1)
}
