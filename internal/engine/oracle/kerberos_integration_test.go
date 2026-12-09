package oracle

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

// TestKerberosElsewhere signs in to oracle-elsewhere, whose host name, which it sends, is not the one its keytab's
// principal names, oracle/oracle: the client asks for oracle/oracle-elsewhere, which the realm lacks, and is refused
// as Kerberos's, naming the principal the server sent.
func TestKerberosElsewhere(t *testing.T) {
	url := os.Getenv("DBSELECT_TEST_ORACLE_ELSEWHERE_URL")
	if url == "" || os.Getenv(kerberosEnv) == "" {
		t.Skipf("DBSELECT_TEST_ORACLE_ELSEWHERE_URL or %s is not set", kerberosEnv)
	}
	_, err := Driver{}.Open(t.Context(), engine.Params{URL: url, Password: "dbselect", ConnectTimeout: 10 * time.Second,
		Kerberos: &kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password}})
	var kerr *kerberos.Error
	if qe := describe(err); !errors.As(err, &kerr) || !strings.Contains(qe.GetMessage(), "oracle/oracle-elsewhere") {
		t.Errorf("err = %v, described as %v", err, qe)
	}
}
