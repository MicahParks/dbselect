package bakfile

import (
	"errors"
	"os"
	"testing"
)

// sealedPassword is what the key of testdata's certificate is under. Its ö is of the code page of the server's system.
const sealedPassword = "Pass wörd-1"

// TestSealed opens a backup that is encrypted by a certificate, of a database that is encrypted by it too. The certificate
// was made for this test.
func TestSealed(t *testing.T) {
	cer, err := os.ReadFile("testdata/sealed.cer")
	if err != nil {
		t.Fatal(err)
	}
	pvk, err := os.ReadFile("testdata/sealed.pvk")
	if err != nil {
		t.Fatal(err)
	}
	for _, password := range []string{"", "Pass word-1", "pass wörd-1"} {
		if _, err := ReadCertificate(cer, pvk, password); err == nil {
			t.Errorf("the password %q opens the key", password)
		}
	}
	if _, err := Open(t.Context(), []string{"testdata/sealed.bak"}, Options{}); !errors.As(err, new(*KeyError)) {
		t.Errorf("without a certificate: %v", err)
	}
	certificate, err := ReadCertificate(cer, pvk, sealedPassword)
	if err != nil {
		t.Fatal(err)
	}
	d, err := Open(t.Context(), []string{"testdata/sealed.bak"}, Options{Certificates: []*Certificate{certificate}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	rows, err := rowsOf(t, tablesOf(d)["notes"])
	if err != nil || len(rows) != 500 || rows[0] != `1|"Note 1"|` || rows[499] != `500|"Note 500"|` {
		t.Errorf("read %d rows, %v", len(rows), err)
	}
	if doubt, err := tablesOf(d)["notes"].Doubt(t.Context()); err != nil || doubt != "" {
		t.Errorf("its log was not read: %s, %v", doubt, err)
	}
}
