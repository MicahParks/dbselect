package mysql

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
)

func TestOfReplicas(t *testing.T) {
	reader := engine.LogReader{Name: "backup@10.0.0.9", Replica: true}
	replica := engine.LogReader{Name: "repl@10.0.0.2", Replica: true}
	for name, test := range map[string]struct {
		readers  []engine.LogReader
		replicas int
		want     int
	}{
		"none":                                {nil, 0, 0},
		"each is counted":                     {[]engine.LogReader{replica}, 1, 1},
		"a reader that is not counted":        {[]engine.LogReader{reader}, 0, 0},
		"which of two is counted":             {[]engine.LogReader{reader, replica}, 1, 0},
		"a replica the login may not look at": {nil, 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := &engine.IndexFacts{Replicas: test.replicas, LogReaders: ofReplicas(test.readers, test.replicas)}
			if len(f.LogReaders) != test.want {
				t.Errorf("named %v, want %d", f.LogReaders, test.want)
			}
			f.NotReplicas([]string{reader.Name})
			if f.Replicas != test.replicas {
				t.Errorf("a word on a reader that is no replica let go of %d", test.replicas-f.Replicas)
			}
		})
	}
}
