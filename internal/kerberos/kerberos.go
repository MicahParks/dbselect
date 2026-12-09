// Package kerberos signs a connection in with Kerberos, in pure Go on gokrb5: the client's ticket from kinit's
// ticket cache, a password, or a keytab, and the GSS-API tokens (RFC 4121) a database's sign-in exchanges. It knows
// no database library: an engine hands its Initiator to its driver.
package kerberos

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jcmturner/gokrb5/v8/client"
	"github.com/jcmturner/gokrb5/v8/config"
	"github.com/jcmturner/gokrb5/v8/credentials"
	"github.com/jcmturner/gokrb5/v8/crypto"
	"github.com/jcmturner/gokrb5/v8/gssapi"
	"github.com/jcmturner/gokrb5/v8/iana/flags"
	"github.com/jcmturner/gokrb5/v8/iana/keyusage"
	"github.com/jcmturner/gokrb5/v8/keytab"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/spnego"
	"github.com/jcmturner/gokrb5/v8/types"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/homedir"
)

// Credentials are how the principal proves itself to the key distribution center.
type Credentials int

const (
	// TicketCache is the ticket kinit got: KRB5CCNAME's file, else /tmp/krb5cc_<uid>.
	TicketCache Credentials = iota + 1
	// Password is the principal's password.
	Password
	// Keytab is a keytab file's key for the principal.
	Keytab
)

// Params are a connection's Kerberos settings. None of them is secret: a password is the connection's.
type Params struct {
	// Principal is user or user@REALM; empty takes the ticket cache's.
	Principal string
	// Realm is the principal's where it names none; empty is the configuration's default realm.
	Realm string
	// KDC is the realm's key distribution center, host or host:port, in place of a krb5.conf.
	KDC         string
	Credentials Credentials
	Keytab      string
	// Config is a krb5.conf's path: empty is KRB5_CONFIG's, else /etc/krb5.conf. It is not read where KDC is set.
	Config string
	// ServicePrincipal is the server's principal in place of the one its engine derives from the host.
	ServicePrincipal string
}

// Error is a sign-in Kerberos refused or could not make: the client's side of it, which no database reports.
type Error struct {
	err error
}

func (e *Error) Error() string { return "kerberos: " + e.err.Error() }
func (e *Error) Unwrap() error { return e.err }

func failed(format string, args ...any) error {
	return &Error{err: fmt.Errorf(format, args...)}
}

// Describe is a Kerberos failure as the client shows it, or nil for another error.
func Describe(err error) *dbselectv1.QueryError {
	var k *Error
	if !errors.As(err, &k) {
		return nil
	}
	return dbselectv1.QueryError_builder{Message: new(k.Error()), Severity: new("ERROR")}.Build()
}

// Initiator is one connection's Kerberos client. Its connections may sign in at once.
type Initiator struct {
	client    *client.Client
	principal string
	// mu orders a login, which gokrb5 does not while it renews a ticket.
	mu       sync.Mutex
	loggedIn bool
	// cacheEnds is when a ticket cache's ticket ends, renewed or not; zero for a password or a keytab, which log in
	// again.
	cacheEnds time.Time
}

// New reads the settings and the credentials they name. A password or a keytab logs in at the first sign-in, so a
// KDC that cannot be reached fails the connection, not this.
func New(p Params, password string) (*Initiator, error) {
	cfg, err := p.config()
	if err != nil {
		return nil, err
	}
	user, realm := splitPrincipal(p.Principal)
	if realm == "" {
		realm = p.Realm
	}
	if realm == "" {
		realm = cfg.LibDefaults.DefaultRealm
	}
	settings := []func(*client.Settings){client.DisablePAFXFAST(true)}
	var cl *client.Client
	switch p.Credentials {
	case TicketCache:
		path, err := cachePath()
		if err != nil {
			return nil, err
		}
		cache, err := credentials.LoadCCache(path)
		if err != nil {
			return nil, failed("no ticket cache at %s, which kinit makes: %w", path, err)
		}
		if cl, err = client.NewFromCCache(cache, cfg, settings...); err != nil {
			return nil, failed("the ticket cache at %s: %w", path, err)
		}
		cached := cache.GetClientPrincipalName().PrincipalNameString() + "@" + cache.GetClientRealm()
		if p.Principal != "" && !strings.EqualFold(cached, user+"@"+realm) {
			return nil, failed("the ticket cache at %s holds %s, not %s", path, cached, user+"@"+realm)
		}
		return &Initiator{client: cl, principal: cached, loggedIn: true, cacheEnds: cacheEnds(cache)}, nil
	case Password:
		if user == "" {
			return nil, failed("a password needs its principal")
		}
		cl = client.NewWithPassword(user, realm, password, cfg, settings...)
	case Keytab:
		if user == "" {
			return nil, failed("a keytab needs the principal whose key it holds")
		}
		kt, err := keytab.Load(homedir.Expand(p.Keytab))
		if err != nil {
			return nil, failed("the keytab at %s: %w", p.Keytab, err)
		}
		cl = client.NewWithKeytab(user, realm, kt, cfg, settings...)
	default:
		return nil, failed("no credentials chosen: a ticket cache, a password, or a keytab")
	}
	if realm == "" {
		return nil, failed("the principal %s names no realm, and the configuration has no default", user)
	}
	return &Initiator{client: cl, principal: user + "@" + realm}, nil
}

// config is the Kerberos configuration: a realm and its KDC as given, else a krb5.conf.
func (p Params) config() (*config.Config, error) {
	if p.KDC != "" {
		_, realm := splitPrincipal(p.Principal)
		if realm == "" {
			realm = p.Realm
		}
		if realm == "" {
			return nil, failed("a KDC needs the realm it serves")
		}
		kdc := p.KDC
		if !strings.Contains(kdc, ":") {
			kdc += ":88"
		}
		// TCP alone: a UDP reply is cut at the network's packet size.
		text := "[libdefaults]\n default_realm = " + realm + "\n udp_preference_limit = 1\n" +
			"[realms]\n " + realm + " = {\n  kdc = " + kdc + "\n }\n"
		cfg, err := config.NewFromString(text)
		if err != nil {
			return nil, failed("the KDC %s of %s: %w", p.KDC, realm, err)
		}
		return cfg, nil
	}
	return fileConfig(p.Config)
}

func splitPrincipal(principal string) (string, string) {
	user, realm, _ := strings.Cut(principal, "@")
	return user, realm
}

// cachePath is kinit's ticket cache: KRB5CCNAME's file, else /tmp/krb5cc_<uid>. gokrb5 reads a file alone, not a
// kernel keyring's or KCM's cache.
func cachePath() (string, error) {
	name := os.Getenv("KRB5CCNAME")
	if name == "" {
		return "/tmp/krb5cc_" + strconv.Itoa(os.Getuid()), nil
	}
	if kind, path, typed := strings.Cut(name, ":"); typed && !strings.HasPrefix(name, "/") {
		if kind != "FILE" {
			return "", failed("KRB5CCNAME is a %s cache, and only a file is read: kinit -c FILE:/tmp/krb5cc_%d makes one", kind, os.Getuid())
		}
		return path, nil
	}
	return name, nil
}

// Principal is the client's principal, user@REALM.
func (i *Initiator) Principal() string {
	return i.principal
}

func (i *Initiator) login() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.loggedIn {
		return nil
	}
	if err := i.client.Login(); err != nil {
		return failed("%s could not log in: %w", i.principal, err)
	}
	i.loggedIn = true
	return nil
}

// Client is the logged-in gokrb5 client, holding a ticket for the service spn, for a driver that makes the exchange
// itself: Trino's signs each request with SPNEGO. It logs in and gets the ticket first, so a refused password,
// keytab, or service is an Error here and not the driver's text.
func (i *Initiator) Client(spn string) (*client.Client, error) {
	if err := i.login(); err != nil {
		return nil, err
	}
	service, _ := splitPrincipal(spn)
	if _, _, err := i.client.GetServiceTicket(service); err != nil {
		return nil, i.noTicket(spn, err)
	}
	return i.client, nil
}

// Close stops the renewal of the client's ticket, which gokrb5 runs from its login until then.
func (i *Initiator) Close() {
	if i != nil {
		i.client.Destroy()
	}
}

// InitSecContext is the GSS-API initial context token for the service, an AP-REQ asking for mutual authentication,
// and the check of the server's AP-REP, which must answer this request's authenticator.
func (i *Initiator) InitSecContext(spn string) ([]byte, func([]byte) error, error) {
	token, c, err := i.initSecContext(spn)
	if err != nil {
		return nil, nil, err
	}
	accept := func(reply []byte) error {
		_, err := c.accept(reply)
		return err
	}
	return token, accept, nil
}

// secContext is a security context the client began: the service, the ticket's session key, and the
// authenticator the server's reply must answer.
type secContext struct {
	spn  string
	key  types.EncryptionKey
	sent types.Authenticator
}

func (i *Initiator) initSecContext(spn string) ([]byte, secContext, error) {
	if err := i.login(); err != nil {
		return nil, secContext{}, err
	}
	service, _ := splitPrincipal(spn)
	ticket, key, err := i.client.GetServiceTicket(service)
	if err != nil {
		return nil, secContext{}, i.noTicket(spn, err)
	}
	gssFlags := []int{gssapi.ContextFlagInteg, gssapi.ContextFlagConf, gssapi.ContextFlagMutual}
	token, err := spnego.NewKRB5TokenAPREQ(i.client, ticket, key, gssFlags, []int{flags.APOptionMutualRequired})
	if err != nil {
		return nil, secContext{}, failed("the request for %s: %w", spn, err)
	}
	b, err := token.Marshal()
	if err != nil {
		return nil, secContext{}, failed("the request for %s: %w", spn, err)
	}
	sent := token.APReq
	if err := sent.DecryptAuthenticator(key); err != nil {
		return nil, secContext{}, failed("the request for %s: %w", spn, err)
	}
	return b, secContext{spn: spn, key: key, sent: sent.Authenticator}, nil
}

// APReq is InitSecContext's AP-REQ without RFC 4121's framing, as Oracle's negotiation carries it, and the same
// check of the server's AP-REP.
func (i *Initiator) APReq(spn string) ([]byte, func([]byte) error, error) {
	framed, accept, err := i.InitSecContext(spn)
	if err != nil {
		return nil, nil, err
	}
	var token spnego.KRB5Token
	if err := token.Unmarshal(framed); err != nil {
		return nil, nil, failed("the request for %s: %w", spn, err)
	}
	b, err := token.APReq.Marshal()
	if err != nil {
		return nil, nil, failed("the request for %s: %w", spn, err)
	}
	return b, accept, nil
}

// accept checks the server's AP-REP: it decrypts with the ticket's session key, which only the service holds, and
// repeats the authenticator's time. Its encrypted part holds the acceptor's subkey, if it chose one.
func (c secContext) accept(reply []byte) (messages.EncAPRepPart, error) {
	var part messages.EncAPRepPart
	rep, err := apRep(reply, c.spn)
	if err != nil {
		return part, err
	}
	plain, err := crypto.DecryptEncPart(rep.EncPart, c.key, keyusage.AP_REP_ENCPART)
	if err != nil {
		return part, failed("%s did not prove itself: %w", c.spn, err)
	}
	if err := part.Unmarshal(plain); err != nil {
		return part, failed("%s's reply: %w", c.spn, err)
	}
	if !part.CTime.Equal(c.sent.CTime) || part.Cusec != c.sent.Cusec {
		return part, failed("%s's reply answers another request", c.spn)
	}
	return part, nil
}

// apRep is the server's AP-REP, framed as RFC 4121's token, which begins with RFC 2743's [APPLICATION 0], or bare.
func apRep(reply []byte, spn string) (messages.APRep, error) {
	var rep messages.APRep
	if len(reply) == 0 {
		return rep, failed("%s did not prove itself: it sent no reply to mutual authentication", spn)
	}
	if reply[0] != 0x60 {
		err := rep.Unmarshal(reply)
		var refused messages.KRBError
		if errors.As(err, &refused) {
			return rep, failed("%s refused: %s", spn, refused.Error())
		}
		if err != nil {
			return rep, failed("%s's reply is no AP-REP: %w", spn, err)
		}
		return rep, nil
	}
	var token spnego.KRB5Token
	if err := token.Unmarshal(reply); err != nil {
		return rep, failed("%s's reply: %w", spn, err)
	}
	if token.IsKRBError() {
		return rep, failed("%s refused: %s", spn, token.KRBError.Error())
	}
	if !token.IsAPRep() {
		return rep, failed("%s's reply is no AP-REP", spn)
	}
	return token.APRep, nil
}
