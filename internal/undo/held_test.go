package undo

import (
	"slices"
	"testing"
)

func TestHeld(t *testing.T) {
	var h Held
	third := MaxBytes / 3
	for _, id := range []string{"a", "b", "c"} {
		if dropped := h.Hold(&Commit{ID: id, size: third, Rows: []Row{{}, {}}}); dropped != nil {
			t.Errorf("%s let go of %v", id, dropped)
		}
	}
	if dropped := h.Hold(&Commit{ID: "d", size: third, Rows: []Row{{}}}); !slices.Equal(dropped, []string{"a"}) {
		t.Errorf("past the most held, let go of %v, want the oldest", dropped)
	}
	if _, ok := h.Find("a"); ok {
		t.Error("the commit let go of is still held")
	}
	b, _ := h.Find("b")
	d, _ := h.Find("d")
	if used := h.Used([]Back{{Commit: b}, {Commit: d}}); !slices.Equal(used, []string{"d"}) {
		t.Errorf("put back whole: %v", used)
	}
	if _, ok := h.Find("b"); !ok {
		t.Error("a commit with a row still to put back is gone")
	}
	if _, ok := h.Find("d"); ok || h.size != 2*third {
		t.Errorf("a commit put back is still held, or its %d bytes counted", h.size)
	}
	// One commit is held however large it is: Apply keeps none past the most.
	h.Clear()
	if dropped := h.Hold(&Commit{ID: "e", size: MaxBytes}); dropped != nil || h.size != MaxBytes {
		t.Errorf("let go of %v, %d bytes held", dropped, h.size)
	}
}
