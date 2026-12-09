package enginetest

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jcmturner/gokrb5/v8/client"
	"github.com/jcmturner/gokrb5/v8/config"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/types"
)

// Realm is the compose realm: its KDC on :1088 and the principal dbselect, whose password is dbselect.
const (
	Realm         = "DBSELECT.TEST"
	RealmKDC      = "localhost:1088"
	RealmUser     = "dbselect"
	RealmPassword = "dbselect"
)

// ShortTickets writes a krb5.conf of the compose realm whose tickets last life, as a client asks for them, and a
// ticket cache of dbselect's from it, as kinit -l writes one: its ticket ends life from now, and the cache's end is
// returned with the two files' paths.
func ShortTickets(t *testing.T, life time.Duration) (string, string, time.Time) {
	t.Helper()
	dir := t.TempDir()
	text := "[libdefaults]\n default_realm = " + Realm + "\n ticket_lifetime = " + life.String() + "\n udp_preference_limit = 1\n" +
		"[realms]\n " + Realm + " = {\n  kdc = " + RealmKDC + "\n }\n"
	conf := filepath.Join(dir, "krb5.conf")
	if err := os.WriteFile(conf, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.NewFromString(text)
	if err != nil {
		t.Fatal(err)
	}
	cl := client.NewWithPassword(RealmUser, Realm, RealmPassword, cfg, client.DisablePAFXFAST(true))
	req, err := messages.NewASReqForTGT(Realm, cfg, cl.Credentials.CName())
	if err != nil {
		t.Fatal(err)
	}
	rep, err := cl.ASExchange(Realm, req, 0)
	if err != nil {
		t.Fatalf("the KDC at %s: %v", RealmKDC, err)
	}
	cache := filepath.Join(dir, "krb5cc")
	if err := os.WriteFile(cache, ccache(t, rep), 0o600); err != nil {
		t.Fatal(err)
	}
	return conf, cache, rep.DecryptedEncPart.EndTime
}

// ccache is MIT's ticket cache, version 4, holding the one ticket an AS exchange got.
func ccache(t *testing.T, rep messages.ASRep) []byte {
	t.Helper()
	ticket, err := rep.Ticket.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	part := rep.DecryptedEncPart
	var b bytes.Buffer
	write := func(v any) { _ = binary.Write(&b, binary.BigEndian, v) }
	data := func(d []byte) {
		write(uint32(len(d)))
		b.Write(d)
	}
	principal := func(name types.PrincipalName, realm string) {
		write(uint32(name.NameType))
		write(uint32(len(name.NameString)))
		data([]byte(realm))
		for _, s := range name.NameString {
			data([]byte(s))
		}
	}
	stamp := func(at time.Time) {
		if at.IsZero() {
			write(uint32(0))
			return
		}
		write(uint32(at.Unix()))
	}
	write(uint16(0x0504))
	write(uint16(0))
	principal(rep.CName, rep.CRealm)
	principal(rep.CName, rep.CRealm)
	principal(part.SName, part.SRealm)
	write(uint16(part.Key.KeyType))
	data(part.Key.KeyValue)
	stamp(part.AuthTime)
	stamp(part.StartTime)
	stamp(part.EndTime)
	stamp(part.RenewTill)
	write(uint8(0))
	flags := make([]byte, 4)
	copy(flags, part.Flags.Bytes)
	b.Write(flags)
	write(uint32(0))
	write(uint32(0))
	data(ticket)
	data(nil)
	return b.Bytes()
}
