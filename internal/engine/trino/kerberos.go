package trino

import (
	"strings"

	"github.com/trinodb/trino-go-client/trino"

	"github.com/MicahParks/dbselect/internal/kerberos"
)

// signIn logs the Kerberos principal in and gives the driver its client, which signs each request with SPNEGO.
// Trino maps the principal to its user, so no user is sent.
func (d *DB) signIn(cfg *trino.Config) error {
	var err error
	if d.initiator, err = kerberos.New(*d.params.Kerberos, d.params.Password); err != nil {
		return err
	}
	spn := servicePrincipal(*d.params.Kerberos, d.params.Host)
	client, err := d.initiator.Client(spn)
	if err != nil {
		return err
	}
	cfg.KerberosEnabled, cfg.KerberosClient = true, client
	// A pattern without @ is the principal as it is, and the host as typed: the driver's canonical name is looked
	// up here, where an SSH tunnel's host may not resolve.
	cfg.KerberosServicePrincipalPattern, cfg.KerberosDisableCanonicalHostname = spn, true
	return nil
}

// servicePrincipal is the coordinator's principal, service/host with no realm, which gokrb5 takes from the
// configuration's: trino/ and the host as typed, or the one named, as service/host[@REALM] or service@host.
func servicePrincipal(k kerberos.Params, host string) string {
	if k.ServicePrincipal == "" {
		return "trino/" + strings.ToLower(host)
	}
	name, after, named := strings.Cut(k.ServicePrincipal, "@")
	if strings.Contains(name, "/") || !named {
		return name
	}
	return name + "/" + after
}
