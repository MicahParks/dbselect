// Package bakfile reads SQL Server's backup files (.bak) without a SQL Server: the tables of the database in one, their
// rows, and its code. It writes nothing. A backup is not to be trusted: every length and place in it is checked, and
// what can't be read is an error by name, never no rows or wrong ones.
//
// The format is not published whole. What is known of it here, and part of the code that reads it, is from hugr lab's
// mssql-extension (https://github.com/hugr-lab/mssql-extension, MIT), whose notice desktop/notices holds.
package bakfile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"

	"github.com/MicahParks/dbselect/internal/crash"
)

// DamageError is a backup that does not hold what it says it does.
type DamageError struct{ What string }

func (e *DamageError) Error() string { return "the backup is damaged: " + e.What }

func damaged(format string, args ...any) error { return &DamageError{fmt.Sprintf(format, args...)} }

// UnreadError is something of a backup that is not read here, by its name.
type UnreadError struct{ What string }

func (e *UnreadError) Error() string { return e.What }

func unread(format string, args ...any) error { return &UnreadError{fmt.Sprintf(format, args...)} }

// CutError is a page that a backup cut short does not reach.
type CutError struct{ What string }

func (e *CutError) Error() string { return e.What }

// guard turns a read outside a page, which only a damaged one leads to, into an error.
func guard(err *error, what func() string) {
	r := recover()
	if r == nil {
		return
	}
	if _, ok := crash.Of(r).Value.(runtime.Error); !ok {
		panic(r)
	}
	*err = damaged("%s holds a length or a place outside it", what())
}

var errClosed = errors.New("the backup was closed")

func u16(b []byte, at int) int    { return int(binary.LittleEndian.Uint16(b[at:])) }
func u32(b []byte, at int) uint32 { return binary.LittleEndian.Uint32(b[at:]) }
func u64(b []byte, at int) uint64 { return binary.LittleEndian.Uint64(b[at:]) }
func i32(b []byte, at int) int32  { return int32(u32(b, at)) }
func i64(b []byte, at int) int64  { return int64(u64(b, at)) }
