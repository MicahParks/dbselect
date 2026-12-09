package kerberos

import (
	"github.com/jcmturner/gofork/encoding/asn1"

	"github.com/jcmturner/gokrb5/v8/gssapi"
	"github.com/jcmturner/gokrb5/v8/spnego"
)

// SPNEGO is one sign-in by SPNEGO (RFC 4178) offering Kerberos alone, as SQL Server's integrated sign-in takes it:
// the initial context token in a NegTokenInit, then the server's AP-REP in its NegTokenResp, checked.
type SPNEGO struct {
	initiator *Initiator
	spn       string
	context   secContext
}

// SPNEGO begins a sign-in to the service spn, service/host or service/host@REALM.
func (i *Initiator) SPNEGO(spn string) *SPNEGO {
	return &SPNEGO{initiator: i, spn: spn}
}

// Start is the NegTokenInit: Kerberos the one mechanism, its initial context token asking for mutual
// authentication.
func (s *SPNEGO) Start() ([]byte, error) {
	token, c, err := s.initiator.initSecContext(s.spn)
	if err != nil {
		return nil, err
	}
	s.context = c
	init := spnego.SPNEGOToken{
		Init: true,
		NegTokenInit: spnego.NegTokenInit{
			MechTypes:      []asn1.ObjectIdentifier{gssapi.OIDKRB5.OID()},
			MechTokenBytes: token,
		},
	}
	b, err := init.Marshal()
	if err != nil {
		return nil, failed("the request for %s: %w", s.spn, err)
	}
	return b, nil
}

// Step checks the server's NegTokenResp: the negotiation complete, on Kerberos, and its AP-REP answering this
// sign-in's request. It ends the client's side, so it answers nothing.
func (s *SPNEGO) Step(reply []byte) error {
	var token spnego.SPNEGOToken
	if err := token.Unmarshal(reply); err != nil {
		return failed("%s's reply: %w", s.spn, err)
	}
	if !token.Resp {
		return failed("%s's reply is no NegTokenResp", s.spn)
	}
	resp := token.NegTokenResp
	mech := resp.SupportedMech
	switch {
	case spnego.NegState(resp.NegState) == spnego.NegStateReject:
		if len(resp.ResponseToken) > 0 {
			_, err := s.context.accept(resp.ResponseToken)
			return err
		}
		return failed("%s refused the sign-in", s.spn)
	case spnego.NegState(resp.NegState) != spnego.NegStateAcceptCompleted:
		return failed("%s did not complete the sign-in: its state is %d", s.spn, resp.NegState)
	case len(mech) > 0 && !mech.Equal(gssapi.OIDKRB5.OID()) && !mech.Equal(gssapi.OIDMSLegacyKRB5.OID()):
		return failed("%s chose the mechanism %s, not Kerberos", s.spn, mech)
	}
	_, err := s.context.accept(resp.ResponseToken)
	return err
}
