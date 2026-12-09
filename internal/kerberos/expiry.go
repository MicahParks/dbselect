package kerberos

import (
	"time"

	"github.com/jcmturner/gokrb5/v8/credentials"
	"github.com/jcmturner/gokrb5/v8/iana/nametype"
	"github.com/jcmturner/gokrb5/v8/types"
)

// cacheEnds is when the cache's ticket for its own realm ends: its renewal's limit where it is renewable, which
// gokrb5 renews it to.
func cacheEnds(cache *credentials.CCache) time.Time {
	tgt, ok := cache.GetEntry(types.PrincipalName{NameType: nametype.KRB_NT_SRV_INST, NameString: []string{"krbtgt", cache.GetClientRealm()}})
	if !ok {
		return time.Time{}
	}
	if tgt.RenewTill.After(tgt.EndTime) {
		return tgt.RenewTill
	}
	return tgt.EndTime
}

// Ended is the refusal of a ticket cache's sign-in once its ticket has ended, which only kinit gets again: nil
// before then, and for a password or a keytab, which log in again.
func (i *Initiator) Ended() error {
	if i == nil || i.cacheEnds.IsZero() || time.Now().Before(i.cacheEnds) {
		return nil
	}
	return failed("the ticket cache's ticket for %s ended at %s: run kinit, then connect again",
		i.principal, i.cacheEnds.Local().Format(time.DateTime))
}

// noTicket is a service ticket refused, a ticket cache's ended said so.
func (i *Initiator) noTicket(spn string, err error) error {
	if ended := i.Ended(); ended != nil {
		return ended
	}
	return failed("no ticket for %s: %w", spn, err)
}
