package kerberos

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jcmturner/gofork/encoding/asn1"
	"github.com/jcmturner/gokrb5/v8/asn1tools"
	"github.com/jcmturner/gokrb5/v8/crypto"
	"github.com/jcmturner/gokrb5/v8/gssapi"
	"github.com/jcmturner/gokrb5/v8/iana/asnAppTag"
	"github.com/jcmturner/gokrb5/v8/iana/errorcode"
	"github.com/jcmturner/gokrb5/v8/iana/etypeID"
	"github.com/jcmturner/gokrb5/v8/iana/keyusage"
	"github.com/jcmturner/gokrb5/v8/iana/msgtype"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/types"
)

func testKey(fill byte) types.EncryptionKey {
	return types.EncryptionKey{KeyType: etypeID.AES256_CTS_HMAC_SHA1_96, KeyValue: bytes.Repeat([]byte{fill}, 32)}
}

func bareReply(t *testing.T, key types.EncryptionKey, ctime time.Time, cusec int) []byte {
	t.Helper()
	part, err := asn1.Marshal(messages.EncAPRepPart{CTime: ctime, Cusec: cusec})
	if err != nil {
		t.Fatal(err)
	}
	enc, err := crypto.GetEncryptedData(asn1tools.AddASNAppTag(part, asnAppTag.EncAPRepPart), key, keyusage.AP_REP_ENCPART, 0)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := asn1.Marshal(messages.APRep{PVNO: 5, MsgType: msgtype.KRB_AP_REP, EncPart: enc})
	if err != nil {
		t.Fatal(err)
	}
	return asn1tools.AddASNAppTag(rep, asnAppTag.APREP)
}

func framed(t *testing.T, tokID []byte, inner []byte) []byte {
	t.Helper()
	oid, err := asn1.Marshal(gssapi.OIDKRB5.OID())
	if err != nil {
		t.Fatal(err)
	}
	return asn1tools.AddASNAppTag(append(append(oid, tokID...), inner...), 0)
}

func refusal(t *testing.T) []byte {
	t.Helper()
	refused := messages.NewKRBError(types.NewPrincipalName(2, "oracle/oracle"), "DBSELECT.TEST", errorcode.KRB_AP_ERR_MODIFIED, "")
	b, err := refused.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAccept(t *testing.T) {
	key := testKey(1)
	ctime := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	sent := types.Authenticator{CTime: ctime, Cusec: 42}
	tests := map[string]struct {
		reply   []byte
		wantErr string
	}{
		"bare":                     {reply: bareReply(t, key, ctime, 42)},
		"framed":                   {reply: framed(t, []byte{2, 0}, bareReply(t, key, ctime, 42))},
		"another key":              {reply: bareReply(t, testKey(2), ctime, 42), wantErr: "did not prove itself"},
		"framed, another key":      {reply: framed(t, []byte{2, 0}, bareReply(t, testKey(2), ctime, 42)), wantErr: "did not prove itself"},
		"another request's time":   {reply: bareReply(t, key, ctime.Add(time.Second), 42), wantErr: "answers another request"},
		"another request's micros": {reply: bareReply(t, key, ctime, 43), wantErr: "answers another request"},
		"no reply":                 {wantErr: "sent no reply"},
		"bare refusal":             {reply: refusal(t), wantErr: "refused"},
		"framed refusal":           {reply: framed(t, []byte{3, 0}, refusal(t)), wantErr: "refused"},
		"no AP-REP":                {reply: []byte{0x30, 0}, wantErr: "no AP-REP"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := secContext{spn: "oracle/oracle@DBSELECT.TEST", key: key, sent: sent}.accept(tc.reply)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var k *Error
			if !errors.As(err, &k) || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %v, want a kerberos.Error with %q", err, tc.wantErr)
			}
		})
	}
}
