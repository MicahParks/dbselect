package access

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestConditions(t *testing.T) { enginetest.FindsAll(t, shop(t)) }
