package postgres

import (
	"crypto/rand"
	"errors"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/MicahParks/dbselect/internal/kerberos"
)

// initiators are the open pools' Kerberos clients by the key each pool's KerberosSpn carries: pgx has one GSS
// provider for the process and tells it nothing of the connection but the SPN, which it passes on untouched.
var initiators sync.Map

func init() {
	pgconn.RegisterGSSProvider(func() (pgconn.GSS, error) { return &gss{}, nil })
}

// spnKeyed is the KerberosSpn that carries the pool's key beside the server's principal.
func spnKeyed(key, spn string) string {
	return key + "|" + spn
}

// register keeps the pool's Initiator under a new key, which unregister drops when the pool closes.
func register(i *kerberos.Initiator) string {
	key := rand.Text()
	initiators.Store(key, i)
	return key
}

// unregister drops the pool's Initiator and stops its ticket's renewal.
func unregister(key string) {
	if i, ok := initiators.LoadAndDelete(key); ok {
		i.(*kerberos.Initiator).Close()
	}
}

// gss is one sign-in's exchange: the initial token, then the check of the server's reply.
type gss struct {
	accept func([]byte) error
}

func (g *gss) GetInitToken(string, string) ([]byte, error) {
	return nil, errors.New("kerberos: the connection names no service principal")
}

func (g *gss) GetInitTokenFromSPN(keyed string) ([]byte, error) {
	key, spn, ok := strings.Cut(keyed, "|")
	if !ok {
		return nil, errors.New("kerberos: the connection's service principal carries no key")
	}
	i, ok := initiators.Load(key)
	if !ok {
		return nil, errors.New("kerberos: the connection's pool is closed")
	}
	token, accept, err := i.(*kerberos.Initiator).InitSecContext(spn)
	if err != nil {
		return nil, err
	}
	g.accept = accept
	return token, nil
}

func (g *gss) Continue(reply []byte) (bool, []byte, error) {
	if g.accept == nil {
		return false, nil, errors.New("kerberos: a reply before the request")
	}
	return true, nil, g.accept(reply)
}
