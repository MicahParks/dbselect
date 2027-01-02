package files

import (
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestConditions(t *testing.T) {
	of := []*dbselectv1.DataFile{
		file(t, t.TempDir(), "kinds.csv", "id,price,rate,day,at,on,mixed,note\n1,1.50,1e300,2026-01-01,2026-01-01 10:30:00,true,5,it's\n2,20,-0.1,2026-01-02,2026-01-02,false,five,\\x00ff\n3,,,,,,007,\n"),
		file(t, t.TempDir(), "kinds.json", `[{"n": 1, "f": 1.5, "big": 12345678901234567890, "on": true, "of": [1, "it's"], "in": {"a": 1.0}, "mixed": 5}, {"n": 2, "f": 2, "on": false, "mixed": "five"}]`),
	}
	enginetest.FindsAll(t, open(t, of...))
	kinds := openText(t, dumpHead+`CREATE TABLE public.kinds (id bigint NOT NULL, amount numeric(40,2), near real, far double precision, at date, seen timestamp with time zone, ok boolean, raw bytea, doc jsonb, list integer[], code character(4), who uuid);
COPY public.kinds (id, amount, near, far, at, seen, ok, raw, doc, list, code, who) FROM stdin;
1	9.50	0.1	1e+300	2026-01-31	2026-01-31 10:30:00+00	t	\\x00ff	{"a": "it's"}	{1,2}	ab  	a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11
2	10000000000000000000000000000000000000.01	NaN	-Infinity	0044-03-15 BC	infinity	f	\\x	[]	{}	abcd	\N
9223372036854775807	-2.25	2	0.1	infinity	\N	\N	\N	\N	\N	\N	\N
\.
`+dumpTail)
	dumps := map[string]engine.DumpFile{"a dump of kinds": kinds}
	for _, path := range []string{"testdata/dumps/small-copy.sql", "testdata/dumps/small-mysql.sql", shopBackup} {
		dumps[path] = openDumpAt(t, path)
	}
	for name, dump := range dumps {
		t.Run(name, func(t *testing.T) {
			for dump.Dump().GetState() == dbselectv1.DumpState_DUMP_STATE_READING {
				time.Sleep(5 * time.Millisecond)
			}
			enginetest.FindsAll(t, dump.(engine.DB))
		})
	}
}
