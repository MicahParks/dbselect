package datacompare

import (
	"errors"
	"fmt"
	"runtime/debug"
)

// crash is a panic of a goroutine that reads a file, which would end the program there. Its caller panics with it
// instead, where the request's own recovery answers for it.
type crash struct {
	value any
	stack []byte
}

func (c *crash) Error() string { return fmt.Sprintf("%v\n\n%s", c.value, c.stack) }

func caught(err *error) {
	if v := recover(); v != nil {
		*err = &crash{value: v, stack: debug.Stack()}
	}
}

// rethrown is the error, or the panic that it was.
func rethrown(err error) error {
	if c := (*crash)(nil); errors.As(err, &c) {
		panic(c)
	}
	return err
}
