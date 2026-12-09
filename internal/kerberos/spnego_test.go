package kerberos

import (
	"strings"
	"testing"

	"github.com/jcmturner/gofork/encoding/asn1"
	"github.com/jcmturner/gokrb5/v8/gssapi"
	"github.com/jcmturner/gokrb5/v8/spnego"
)

func TestSPNEGOStep(t *testing.T) {
	resp := func(state spnego.NegState, mech asn1.ObjectIdentifier, token []byte) []byte {
		t.Helper()
		b, err := (&spnego.SPNEGOToken{Resp: true, NegTokenResp: spnego.NegTokenResp{
			NegState: asn1.Enumerated(state), SupportedMech: mech, ResponseToken: token,
		}}).Marshal()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	tests := map[string]struct {
		reply   []byte
		wantErr string
	}{
		"a reply that is no SPNEGO": {reply: []byte{1, 2, 3}, wantErr: "MSSQLSvc/db:1433's reply"},
		"a refusal":                 {reply: resp(spnego.NegStateReject, nil, nil), wantErr: "refused the sign-in"},
		"a negotiation not complete": {reply: resp(spnego.NegStateAcceptIncomplete, gssapi.OIDKRB5.OID(), nil),
			wantErr: "did not complete the sign-in: its state is 1"},
		"another mechanism chosen": {reply: resp(spnego.NegStateAcceptCompleted, gssapi.OIDSPNEGO.OID(), nil),
			wantErr: "not Kerberos"},
		"no AP-REP for mutual authentication": {reply: resp(spnego.NegStateAcceptCompleted, gssapi.OIDKRB5.OID(), nil),
			wantErr: "it sent no reply to mutual authentication"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s := &SPNEGO{spn: "MSSQLSvc/db:1433", context: secContext{spn: "MSSQLSvc/db:1433", key: testKey(1)}}
			err := s.Step(tt.reply)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
