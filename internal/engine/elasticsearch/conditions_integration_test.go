package elasticsearch

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestConditions(t *testing.T) {
	const index = "dbselect_conditions"
	long := strings.Repeat("a long text's words ", 20)
	for name, raw := range servers(t) {
		t.Run(name, func(t *testing.T) {
			c := clusterOf(t, raw)
			c.openSearch = strings.HasPrefix(name, "OpenSearch")
			seed(t, c)
			c.do(t, http.MethodDelete, "/"+index, "", "", http.StatusNotFound)
			t.Cleanup(func() { c.do(t, http.MethodDelete, "/"+index, "", "", http.StatusNotFound) })
			c.do(t, http.MethodPut, "/"+index, "application/json", `{"mappings":{"properties":{
				"b":{"type":"byte"},"s":{"type":"short"},"l":{"type":"long"},"f":{"type":"float"},"h":{"type":"half_float"},"sc":{"type":"scaled_float","scaling_factor":100},
				"at":{"type":"date"},"nanos":{"type":"date_nanos"},"raw":{"type":"binary"},"k":{"type":"keyword"},"words":{"type":"text"}}}}`)
			c.do(t, http.MethodPost, "/"+index+"/_bulk?refresh=true", "application/x-ndjson", fmt.Sprintf(`{"index":{"_id":"1"}}
{"b":-5,"s":300,"l":-9223372036854775808,"f":0.1,"h":0.1,"sc":1.25,"at":"2026-01-31T10:30:00.123Z","nanos":"2026-01-31T10:30:00.123456789Z","raw":"3q0=","k":"it's \"a\" \\ b 100%%","words":"it's \"a\" \\ b 100%%","mapped":"it's \"a\" \\ b 100%%","longer":%[1]q}
{"index":{"_id":"2"}}
{"b":5,"s":3,"l":9223372036854775807,"f":1234567.9,"h":65504,"sc":-0.01,"at":"1815-12-10","nanos":"2026-01-31T10:30:00Z","raw":"","k":"","words":%[1]q,"mapped":"2026","longer":"x"}
{"index":{"_id":"3"}}
{"words":"?!","mapped":"?!"}
`, long))
			db := openURL(t, engine.Params{URL: raw})
			for _, of := range []string{"dbselect_people", index} {
				enginetest.Finds(t, db, db.Info().DefaultSchema, of, 10)
			}
		})
	}
}
