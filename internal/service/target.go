package service

import (
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

// kerberosCredentials is each value of a Kerberos sign-in's credentials key as the API carries it.
var kerberosCredentials = map[string]dbselectv1.KerberosCredentials{
	config.KerberosTicketCache: dbselectv1.KerberosCredentials_KERBEROS_CREDENTIALS_TICKET_CACHE,
	config.KerberosPassword:    dbselectv1.KerberosCredentials_KERBEROS_CREDENTIALS_PASSWORD,
	config.KerberosKeytab:      dbselectv1.KerberosCredentials_KERBEROS_CREDENTIALS_KEYTAB,
}

// kerberosOf is a server's Kerberos sign-in as the config file keeps it, or nil for none.
func kerberosOf(k *dbselectv1.Kerberos) (*config.Kerberos, error) {
	if k == nil {
		return nil, nil
	}
	credentials := keyOf(kerberosCredentials, k.GetCredentials())
	if credentials == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "a Kerberos sign-in needs its credentials: a ticket cache, a password, or a keytab")
	}
	return &config.Kerberos{
		Credentials:      credentials,
		Principal:        k.GetPrincipal(),
		Realm:            k.GetRealm(),
		KDC:              k.GetKdc(),
		Keytab:           k.GetKeytab(),
		Config:           k.GetConfig(),
		ServicePrincipal: k.GetServicePrincipal(),
	}, nil
}

// kerberosProto is an entry's Kerberos sign-in as the API carries it, or nil for none.
func kerberosProto(k *config.Kerberos) *dbselectv1.Kerberos {
	if k == nil {
		return nil
	}
	b := dbselectv1.Kerberos_builder{
		Principal:        proto.String(k.Principal),
		Realm:            proto.String(k.Realm),
		Kdc:              proto.String(k.KDC),
		Keytab:           proto.String(k.Keytab),
		Config:           proto.String(k.Config),
		ServicePrincipal: proto.String(k.ServicePrincipal),
	}
	if credentials, ok := kerberosCredentials[k.Credentials]; ok {
		b.Credentials = credentials.Enum()
	}
	return b.Build()
}

// oracleOf is a server's TNS alias and wallet as the config file keeps them, or nil for none.
func oracleOf(o *dbselectv1.OracleTarget) *config.Oracle {
	if o == nil {
		return nil
	}
	return &config.Oracle{TNSAlias: o.GetTnsAlias(), TNSAdmin: o.GetTnsAdmin(), Wallet: o.GetWallet()}
}

// oracleProto is an entry's TNS alias and wallet as the API carries them, or nil for none.
func oracleProto(o *config.Oracle) *dbselectv1.OracleTarget {
	if o == nil {
		return nil
	}
	return dbselectv1.OracleTarget_builder{
		TnsAlias: proto.String(o.TNSAlias),
		TnsAdmin: proto.String(o.TNSAdmin),
		Wallet:   proto.String(o.Wallet),
	}.Build()
}

// awsOf is a DynamoDB target's region and profile as the config file keeps them, nil where it names neither: its
// session token is Connect's alone.
func awsOf(a *dbselectv1.AwsTarget) *config.AWS {
	region, profile := strings.TrimSpace(a.GetRegion()), strings.TrimSpace(a.GetProfile())
	if region == "" && profile == "" {
		return nil
	}
	return &config.AWS{Region: region, Profile: profile}
}

// awsProto is an entry's region and profile as the API carries them, or nil for none.
func awsProto(a *config.AWS) *dbselectv1.AwsTarget {
	if a == nil {
		return nil
	}
	return dbselectv1.AwsTarget_builder{Region: proto.String(a.Region), Profile: proto.String(a.Profile)}.Build()
}

// clientCertificateOf is a client certificate as the config file keeps it, or nil for none.
func clientCertificateOf(c *dbselectv1.ClientCertificate) *config.ClientCertificate {
	if c == nil {
		return nil
	}
	return &config.ClientCertificate{Certificate: c.GetCertificate(), Key: c.GetKey()}
}

// clientCertificateProto is an entry's client certificate as the API carries it, or nil for none.
func clientCertificateProto(c *config.ClientCertificate) *dbselectv1.ClientCertificate {
	if c == nil {
		return nil
	}
	return dbselectv1.ClientCertificate_builder{
		Certificate: proto.String(c.Certificate),
		Key:         proto.String(c.Key),
	}.Build()
}
