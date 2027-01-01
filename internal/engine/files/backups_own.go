package files

import (
	"encoding/hex"
	"fmt"

	"github.com/MicahParks/dbselect/internal/bakfile"
)

// appendOwn writes a path of a hierarchy or a shape as the server's ToString does, and is false where the bytes are not
// read for certain.
func (t *backupTable) appendOwn(out []byte, i int, b []byte) ([]byte, bool) {
	return bakfile.AppendOwn(out, t.Table.Columns[i].Base, b, t.source.backup.ExactDigits())
}

// appendOwnShown is appendOwn for a screen: what is not read for certain is its bytes, and says so.
func (t *backupTable) appendOwnShown(out []byte, i int, b []byte) []byte {
	out, ok := t.appendOwn(out, i, b)
	if ok {
		return out
	}
	return appendHex(append(out, "not read for certain, its bytes are "...), b)
}

// appendOwnGiven is appendOwn for a copy to another database: a shape is written with the number of its system, as SQL
// Server's own reader gives it, and what is not read for certain stops the copy.
func (t *backupTable) appendOwnGiven(out []byte, i int, b []byte) ([]byte, error) {
	c := t.Table.Columns[i]
	if c.Base != "hierarchyid" && len(b) >= 4 {
		out = append(bakfile.AppendSRID(append(out, "SRID="...), b), ';')
	}
	out, ok := t.appendOwn(out, i, b)
	if !ok {
		return out, fmt.Errorf("%s.%s has a %s in %s that is not read for certain, whose bytes are %s: restore the backup to copy it, or leave the column out",
			t.schema, t.name, c.Base, c.Name, appendHex(nil, b[:min(len(b), 64)]))
	}
	return out, nil
}

func appendHex(out, b []byte) []byte { return hex.AppendEncode(append(out, "0x"...), b) }
