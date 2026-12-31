// Package parquetfile reads a Parquet file's rows for an import and writes a result's rows as one, each value to and
// from the text a cell holds. A file that is read is taken as hostile: what it claims is checked before memory is
// made for it, and a panic of the library is an error of the file's.
package parquetfile

import (
	"errors"
	"fmt"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

var (
	ErrNotParquet = errors.New("this is not a Parquet file: it does not begin and end as one")
	ErrEncrypted  = errors.New("this Parquet file is encrypted, and dbSelect does not open encrypted ones")
	// ErrChanged is a file that is not as it was when its columns were read.
	ErrChanged = errors.New("the file changed since its columns were read: choose it again")
)

// DamagedError is a file that breaks Parquet's own rules, found after Rows rows were read.
type DamagedError struct {
	Why  string
	Rows uint64
}

func (e *DamagedError) Error() string { return "this Parquet file is damaged: " + e.Why }

func damaged(why string) error { return &DamagedError{Why: why} }

// TooLargeError is a file that unpacks to more than is read of one.
type TooLargeError struct {
	Limit int64
	What  string
	Rows  uint64
}

func (e *TooLargeError) Error() string {
	return fmt.Sprintf("this Parquet file is too large when unpacked: %s takes more than %d MB", e.What, e.Limit>>20)
}

// Column is one of a file's columns.
type Column struct {
	Name string
	// Type is the file's own, for a person to read.
	Type string
	Kind dbselectv1.ParquetKind
	// Required holds no NULL.
	Required bool
	// Nested is a list, a map, or a struct, whose values are JSON text.
	Nested bool
	// Unknown is a type with no reading of its own.
	Unknown          bool
	Precision, Scale int
	Bits             int
	Unsigned         bool
}

const (
	kindText      = dbselectv1.ParquetKind_PARQUET_KIND_TEXT
	kindInteger   = dbselectv1.ParquetKind_PARQUET_KIND_INTEGER
	kindDecimal   = dbselectv1.ParquetKind_PARQUET_KIND_DECIMAL
	kindDouble    = dbselectv1.ParquetKind_PARQUET_KIND_DOUBLE
	kindBoolean   = dbselectv1.ParquetKind_PARQUET_KIND_BOOLEAN
	kindDate      = dbselectv1.ParquetKind_PARQUET_KIND_DATE
	kindTime      = dbselectv1.ParquetKind_PARQUET_KIND_TIME
	kindTimestamp = dbselectv1.ParquetKind_PARQUET_KIND_TIMESTAMP
	kindInstant   = dbselectv1.ParquetKind_PARQUET_KIND_INSTANT
	kindUUID      = dbselectv1.ParquetKind_PARQUET_KIND_UUID
	kindJSON      = dbselectv1.ParquetKind_PARQUET_KIND_JSON
	kindBytes     = dbselectv1.ParquetKind_PARQUET_KIND_BYTES
)
