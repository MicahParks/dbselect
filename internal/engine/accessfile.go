package engine

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// AccessFile is a Microsoft Access database open as a connection. It is only read.
type AccessFile interface {
	DB
	// AccessFile is what is in the file beside its rows, and how the file is now.
	AccessFile() *dbselectv1.AccessFile
	// ConvertSource is the file as a conversion reads it.
	ConvertSource(ctx context.Context, schema string) (ConvertSource, error)
}
