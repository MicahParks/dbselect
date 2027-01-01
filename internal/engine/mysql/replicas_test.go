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

func TestOthers(t *testing.T) {
	for name, test := range map[string]struct {
		members   int
		addresses string
		want      int
	}{
		"alone":                   {1, "10.0.0.1:3306", 0},
		"three nodes":             {3, "10.0.0.1:3306,10.0.0.2:3306,10.0.0.3:3306", 2},
		"two and an arbitrator":   {3, "10.0.0.1:3306,,10.0.0.3:3306", 1},
		"addresses not read":      {3, "", 2},
		"a group, with none":      {2, "", 1},
		"one in no address, left": {1, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			if n := others(test.members, test.addresses); n != test.want {
				t.Errorf("%d others, want %d", n, test.want)
			}
		})
	}
}

func TestReaderName(t *testing.T) {
	first, later := readerName(7, "repl", "10.0.0.2:4000", "mysqld"), readerName(9, "repl", "10.0.0.2:4100", "mysqld")
	if first != "repl@10.0.0.2 (mysqld), session 7" {
		t.Errorf("named %q", first)
	}
	f := &engine.IndexFacts{Replicas: 1, LogReaders: []engine.LogReader{{Name: later, Replica: true}}}
	f.NotReplicas([]string{first})
	if f.Replicas != 1 {
		t.Error("a word on one session let go of a replica attached later")
	}
}
