package mongodb

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestDeclaration(t *testing.T) {
	enginetest.Declares(t, Driver{}, (*ReplicaSet)(nil))
}
