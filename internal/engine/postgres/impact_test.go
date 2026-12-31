package postgres

import "testing"

func TestWidens(t *testing.T) {
	numeric := func(precision, scale int32) int32 { return precision<<16 | scale + 4 }
	const bpcharOID, textOID = 1042, 25
	for name, c := range map[string]struct {
		oid            uint32
		from, to       int32
		widened, known bool
	}{
		"the same":                    {oid: textOID, from: -1, to: -1, widened: true, known: true},
		"varchar longer":              {oid: varcharOID, from: 24, to: 54, widened: true, known: true},
		"varchar without a limit":     {oid: varcharOID, from: 24, to: -1, widened: true, known: true},
		"varchar given a limit":       {oid: varcharOID, from: -1, to: 24, known: true},
		"varchar shorter":             {oid: varcharOID, from: 54, to: 24, known: true},
		"numeric with more digits":    {oid: numericOID, from: numeric(10, 2), to: numeric(12, 2), widened: true, known: true},
		"numeric with another scale":  {oid: numericOID, from: numeric(10, 2), to: numeric(12, 4), known: true},
		"numeric without a precision": {oid: numericOID, from: numeric(10, 2), to: -1, widened: true, known: true},
		"numeric given a precision":   {oid: numericOID, from: -1, to: numeric(10, 2), known: true},
		"timestamp at full precision": {oid: timestampOID, from: 3, to: -1, widened: true, known: true},
		"timestamp at less":           {oid: timestampOID, from: -1, to: 3, known: true},
		"char longer":                 {oid: bpcharOID, from: 14, to: 24, known: true},
		"a type with no rule":         {oid: 1186, from: -1, to: 3},
	} {
		t.Run(name, func(t *testing.T) {
			if widened, known := widens(c.oid, c.from, c.to); widened != c.widened || known != c.known {
				t.Errorf("widened %v, known %v", widened, known)
			}
		})
	}
}
