package service

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestPace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := pace{every: time.Second}
		for i, step := range []struct {
			after time.Duration
			at    []int
			due   bool
		}{
			{0, []int{0, 1}, true},
			{time.Second / 2, []int{0, 1}, false},
			{time.Second / 2, []int{0, 1}, true},
			{0, []int{1, 1}, true},
			{0, []int{1, 1}, false},
			{0, []int{1, 2}, true},
		} {
			time.Sleep(step.after)
			if got := p.due(step.at...); got != step.due {
				t.Fatalf("Step %d at %v is due: %v, and should be %v.", i, step.at, got, step.due)
			}
		}
		late := pace{every: time.Second, last: time.Now()}
		if late.due() {
			t.Fatal("One that starts as said was due at once.")
		}
	})
}
