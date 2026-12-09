package service

import (
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

func TestKerberosCredentials(t *testing.T) {
	tests := map[string]struct {
		credentials dbselectv1.KerberosCredentials
		want        string
	}{
		"a ticket cache": {credentials: dbselectv1.KerberosCredentials_KERBEROS_CREDENTIALS_TICKET_CACHE, want: config.KerberosTicketCache},
		"a password":     {credentials: dbselectv1.KerberosCredentials_KERBEROS_CREDENTIALS_PASSWORD, want: config.KerberosPassword},
		"a keytab":       {credentials: dbselectv1.KerberosCredentials_KERBEROS_CREDENTIALS_KEYTAB, want: config.KerberosKeytab},
		"none":           {credentials: dbselectv1.KerberosCredentials_KERBEROS_CREDENTIALS_UNSPECIFIED},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			sent := dbselectv1.Kerberos_builder{
				Credentials:      tt.credentials.Enum(),
				Principal:        proto.String("alice"),
				Realm:            proto.String("EXAMPLE.COM"),
				Kdc:              proto.String("kdc.example.com:88"),
				Keytab:           proto.String("/etc/alice.keytab"),
				Config:           proto.String("/etc/krb5.conf"),
				ServicePrincipal: proto.String("postgres/db.example.com"),
			}.Build()
			kept, err := kerberosOf(sent)
			if tt.want == "" {
				if err == nil {
					t.Fatalf("kerberosOf took %v", tt.credentials)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if kept.Credentials != tt.want {
				t.Fatalf("kept %q, want %q", kept.Credentials, tt.want)
			}
			if back := kerberosProto(kept); !proto.Equal(back, sent) {
				t.Fatalf("read back %v, want %v", back, sent)
			}
		})
	}
}
