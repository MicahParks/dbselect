package sqlserver

import (
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/microsoft/go-mssqldb/integratedauth"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/MicahParks/dbselect/internal/kerberos"
)

// authenticator names the provider that signs a connection in with its own Kerberos initiator; initiatorParam is the
// setting that says which.
const (
	authenticator  = "dbselect-kerberos"
	initiatorParam = "dbselect-initiator"
)

// servicePrincipal is the server's principal derived from the host as typed, as the driver derives it.
const servicePrincipal = "MSSQLSvc/<host>:<port>"

var (
	initiators sync.Map
	lastID     atomic.Uint64
)

func init() {
	if err := integratedauth.SetIntegratedAuthenticationProvider(authenticator, integratedauth.ProviderFunc(provide)); err != nil {
		panic(err)
	}
}

// signIn is a pool's Kerberos sign-in: its initiator, registered for the provider until the pool closes.
type signIn struct {
	id        string
	initiator *kerberos.Initiator
}

// withKerberos sets the driver to sign in by p's Kerberos settings, as the principal the host derives unless they name
// the server's own.
func withKerberos(cfg *msdsn.Config, p kerberos.Params, password string) (*signIn, error) {
	initiator, err := kerberos.New(p, password)
	if err != nil {
		return nil, err
	}
	s := &signIn{id: strconv.FormatUint(lastID.Add(1), 10), initiator: initiator}
	initiators.Store(s.id, initiator)
	if cfg.Parameters == nil {
		cfg.Parameters = map[string]string{}
	}
	cfg.Parameters["authenticator"] = authenticator
	cfg.Parameters[initiatorParam] = s.id
	cfg.User, cfg.Password = "", ""
	cfg.ServerSPN = p.ServicePrincipal
	if cfg.ServerSPN == "" {
		cfg.ServerSPN = strings.NewReplacer("<host>", cfg.Host, "<port>", strconv.FormatUint(portOf(*cfg), 10)).Replace(servicePrincipal)
	}
	return s, nil
}

// close forgets the sign-in, once the pool is closed.
func (s *signIn) close() {
	if s != nil {
		initiators.Delete(s.id)
		s.initiator.Close()
	}
}

func portOf(cfg msdsn.Config) uint64 {
	if cfg.Port == 0 {
		return DefaultPort
	}
	return cfg.Port
}

func provide(cfg msdsn.Config) (integratedauth.IntegratedAuthenticator, error) {
	initiator, ok := initiators.Load(cfg.Parameters[initiatorParam])
	if !ok {
		return nil, errors.New("sqlserver: the connection's Kerberos sign-in is closed")
	}
	return &spnego{s: initiator.(*kerberos.Initiator).SPNEGO(cfg.ServerSPN)}, nil
}

// spnego is one connection's sign-in as the driver asks for it.
type spnego struct {
	s *kerberos.SPNEGO
}

func (a *spnego) InitialBytes() ([]byte, error) {
	return a.s.Start()
}

func (a *spnego) NextBytes(reply []byte) ([]byte, error) {
	return nil, a.s.Step(reply)
}

func (*spnego) Free() {}
