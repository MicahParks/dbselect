package sqlserver

import (
	"crypto/x509"
	"encoding/pem"
	"testing"
)

// negativeSerial is a certificate like the one SQL Server 2017 makes for itself, whose serial number may be negative.
const negativeSerial = `-----BEGIN CERTIFICATE-----
MIIBkDCCATegAwIBAgII/ty6mHZUMhEwCgYIKoZIzj0EAwIwIzEhMB8GA1UEAwwY
U1NMX1NlbGZfU2lnbmVkX0ZhbGxiYWNrMCAXDTI3MDEwMTAyMDU1MFoYDzIxMjYx
MjA4MDIwNTUwWjAjMSEwHwYDVQQDDBhTU0xfU2VsZl9TaWduZWRfRmFsbGJhY2sw
WTATBgcqhkjOPQIBBggqhkjOPQMBBwNCAAQZ0c+GD0+0vrnhtdoIhEsN/r2kMcUM
M7QIq0HU3+pfpLmvhhm+Tj9H94M2x2LKxaDxuFJn9F4PmQi6GKRbKOC5o1MwUTAd
BgNVHQ4EFgQU7hVJjZqpHohb6ambjBMGgy991jcwHwYDVR0jBBgwFoAU7hVJjZqp
Hohb6ambjBMGgy991jcwDwYDVR0TAQH/BAUwAwEB/zAKBggqhkjOPQQDAgNHADBE
AiBc0KPpnaVPrqTZANDYf8JBGWKwcUxmRYv1xu7weTGE2AIgeKjRpjSc9ZNmGhN5
uTf/fCae6SEvzH0So1fpjGmlqwg=
-----END CERTIFICATE-----`

func TestNegativeSerial(t *testing.T) {
	block, _ := pem.Decode([]byte(negativeSerial))
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("a connection to an older SQL Server would fail: %v", err)
	}
	if certificate.SerialNumber.Sign() >= 0 {
		t.Fatal("the certificate's serial number is not negative, so this proves nothing")
	}
}
