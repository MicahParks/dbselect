package oracle

import (
	"errors"
	"testing"

	"github.com/sijms/go-ora/v3/network"
)

// TestEveryJob falls back to the jobs a login may reach on each way a release refuses the others.
func TestEveryJob(t *testing.T) {
	for code, every := range map[int]bool{0: true, 942: false, 1031: false, 41900: false, 1013: true} {
		read := ""
		got, err := everyJob(func(prefix string) error {
			if read += prefix + " "; code != 0 && prefix == "dba" {
				return &network.OracleError{ErrCode: code}
			}
			return nil
		})
		if want := map[bool]string{true: "dba ", false: "dba all "}[every]; got != every || read != want || (err != nil) != (code == 1013) {
			t.Errorf("ORA-%d: every is %v after %sand %v", code, got, read, err)
		}
		if err != nil && !errors.As(err, new(*network.OracleError)) {
			t.Error(err)
		}
	}
}
