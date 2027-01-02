package session

import (
	"context"
	"testing"
	"time"
)

func TestManagerExpiry(t *testing.T) {
	now := time.Unix(0, 0)
	m := NewManager(Idle{Session: func() time.Duration { return time.Minute }, Import: func() time.Duration { return time.Second }, Transaction: func() time.Duration { return time.Hour }})
	m.now = func() time.Time { return now }

	s := m.Create()
	if _, ok := m.Get(s.ID, true); !ok {
		t.Fatal("fresh session not found")
	}
	now = now.Add(59 * time.Second)
	if _, ok := m.Get(s.ID, true); !ok {
		t.Fatal("touched session expired early")
	}
	now = now.Add(61 * time.Second)
	if _, ok := m.Get(s.ID, true); ok {
		t.Fatal("idle session still found")
	}
	if m.Len() != 0 {
		t.Fatalf("Len = %d", m.Len())
	}
}

// A look that is not use: the chart list a screen polls must not keep an idle session open.
func TestALookDoesNotHoldASession(t *testing.T) {
	now := time.Unix(0, 0)
	m := NewManager(Idle{Session: func() time.Duration { return time.Minute }, Import: func() time.Duration { return time.Second }, Transaction: func() time.Duration { return time.Hour }})
	m.now = func() time.Time { return now }
	s := m.Create()
	for range 3 {
		now = now.Add(25 * time.Second)
		if got, ok := m.Get(s.ID, false); now.Sub(time.Unix(0, 0)) <= time.Minute && (!ok || got != s) {
			t.Fatalf("the session was not found %v in", now.Sub(time.Unix(0, 0)))
		}
	}
	if _, ok := m.Get(s.ID, true); ok || m.Len() != 0 {
		t.Fatal("looks kept the session past its idle timeout")
	}
}

func TestManagerSweep(t *testing.T) {
	now := time.Unix(0, 0)
	m := NewManager(Idle{Session: func() time.Duration { return time.Minute }, Import: func() time.Duration { return time.Second }, Transaction: func() time.Duration { return time.Hour }})
	m.now = func() time.Time { return now }
	m.Create()
	now = now.Add(30 * time.Second)
	m.Create()
	steps := []struct {
		name    string
		advance time.Duration
		want    int
	}{
		{"nothing idle yet", 0, 0},
		{"the older session idles out", 45 * time.Second, 1},
		{"then the newer one", time.Minute, 1},
		{"nothing left", time.Hour, 0},
	}
	for _, step := range steps {
		now = now.Add(step.advance)
		if got := m.Sweep(); got != step.want {
			t.Fatalf("%s: Sweep = %d, want %d", step.name, got, step.want)
		}
	}
	if m.Len() != 0 {
		t.Fatalf("Len = %d", m.Len())
	}
}

func TestHold(t *testing.T) {
	now := time.Unix(0, 0)
	hour := func() time.Duration { return time.Hour }
	m := NewManager(Idle{Session: hour, Import: hour, Transaction: hour})
	m.now = func() time.Time { return now }
	s := m.Create()
	first, second := m.Hold(s.ID), m.Hold(s.ID)
	now = now.Add(2 * time.Hour)
	first()
	now = now.Add(2 * time.Hour)
	if n := m.Sweep(); n != 0 {
		t.Fatal("a session was closed under a request still running")
	}
	if _, ok := m.Get(s.ID, false); !ok {
		t.Fatal("a session was lost under a request still running")
	}
	second()
	now = now.Add(time.Hour)
	if n := m.Sweep(); n != 0 {
		t.Fatal("the idle time was not counted from the request's end")
	}
	now = now.Add(time.Second)
	if n := m.Sweep(); n != 1 {
		t.Fatalf("Sweep = %d after an idle hour, want 1", n)
	}
	m.Hold("gone")()
}

func TestSessionConns(t *testing.T) {
	s := &Session{ID: "s"}
	a := s.Add("a", nil, "saved", Marks{})
	s.Add("b", nil, "", Marks{})
	if got := s.Conns(); len(got) != 2 || got[0] != a {
		t.Fatalf("Conns = %v", got)
	}
	if c, ok := s.Conn("a"); !ok || c.SavedName != "saved" {
		t.Fatalf("Conn(a) = %v, %v", c, ok)
	}
	if _, ok := s.Remove("a"); !ok {
		t.Fatal("Remove(a) failed")
	}
	if _, ok := s.Conn("a"); ok {
		t.Fatal("removed connection still found")
	}
	if _, ok := s.Remove("a"); ok {
		t.Fatal("second Remove(a) succeeded")
	}
}

func TestContext(t *testing.T) {
	if _, ok := FromContext(t.Context()); ok {
		t.Fatal("empty context has a session")
	}
	s := &Session{ID: "s"}
	if got, ok := FromContext(NewContext(t.Context(), s)); !ok || got != s {
		t.Fatal("session not round-tripped")
	}
}

func TestASessionThatEndsStopsItsWork(t *testing.T) {
	hour := func() time.Duration { return time.Hour }
	m := NewManager(Idle{Session: hour, Import: hour, Transaction: hour})
	s := m.Create()
	c := s.Add("conn", &database{}, "", Marks{})
	converting, stopConversion := context.WithCancel(t.Context())
	filling, stopFill := context.WithCancel(t.Context())
	s.HoldConversion(&Conversion{ID: "conversion", Source: c.ID, Target: c.ID, Cancel: stopConversion})
	s.HoldFill(&TestDataFill{ID: "fill", Conn: c.ID, Cancel: stopFill})
	m.CloseAll()
	if converting.Err() == nil || filling.Err() == nil {
		t.Fatalf("The session ended, and its conversion (%v) or its fill (%v) runs on.", converting.Err(), filling.Err())
	}
}
