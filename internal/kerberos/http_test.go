package kerberos

import (
	"net/http"
	"testing"
)

func TestHTTPWithoutReply(t *testing.T) {
	tests := map[string]struct {
		status  int
		refused bool
	}{
		"a success is refused":               {status: http.StatusOK, refused: true},
		"an error is its client's to report": {status: http.StatusUnauthorized},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h := &HTTP{SPN: "HTTP/localhost"}
			err := h.check(nil, &http.Response{StatusCode: tt.status, Header: http.Header{"Www-Authenticate": {"Basic realm=\"x\""}}})
			if (err != nil) != tt.refused {
				t.Errorf("err = %v", err)
			}
		})
	}
}
