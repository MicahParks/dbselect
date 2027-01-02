package engine

import (
	"errors"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// AuroraInstance is an instance as an Amazon Aurora cluster lists it. Region is set in a global database's list alone,
// where two instances may share a name.
type AuroraInstance struct {
	Name, Session, Region string
}

// auroraWriter is every cluster's name for its writer's session. A reader's is its own, the same on each instance that
// lists it.
const auroraWriter = "MASTER_SESSION_ID"

// ErrAuroraList is a cluster's list of its instances that may leave one out, or that can't tell one from another's.
var ErrAuroraList = errors.New("the list of the Aurora cluster's instances does not have this one, or has one with no session")

// Aurora takes the instances an Aurora cluster lists, and those of its global database, the last known of each last. Its
// readers share the writer's storage and follow no log, so nothing else names them. own is the name of the server read.
func (f *IndexFacts) Aurora(own string, cluster, global []AuroraInstance) error {
	cluster, global = latest(cluster), latest(global)
	all := slices.Concat(global, cluster)
	at := slices.IndexFunc(cluster, func(x AuroraInstance) bool { return x.Name == own })
	if own == "" || at < 0 || slices.ContainsFunc(all, func(x AuroraInstance) bool { return x.Session == "" }) {
		return ErrAuroraList
	}
	session, writer := cluster[at].Session, ""
	for _, x := range all {
		switch {
		case x.Session == auroraWriter:
			if x.Name != own && writer == "" {
				writer = x.Name
				f.others = append(f.others, writer+" (the writer)")
			}
		case !slices.Contains(f.Readers, x.Session):
			f.Readers = append(f.Readers, x.Session)
			if x.Session == session {
				continue
			}
			name := x.Name
			if x.Region != "" {
				name += " in " + x.Region
			}
			f.others = append(f.others, name)
		}
	}
	slices.Sort(f.others)
	// The others are the readers, and the writer in place of this one where it is a reader.
	f.Peers += len(f.Readers)
	if session != auroraWriter {
		// A reader follows its own cluster's writer and no other server.
		f.Standby, f.Server = true, "Aurora reader "+session
	}
	return nil
}

// latest is the last of each name: an instance that restarted has a new session, and may be listed by the old one too.
func latest(list []AuroraInstance) []AuroraInstance {
	var out []AuroraInstance
	for _, x := range list {
		out = slices.DeleteFunc(out, func(y AuroraInstance) bool { return x.Name == y.Name && x.Region == y.Region })
		out = append(out, x)
	}
	return out
}

// clustered reports two servers that list a reader alike: they are instances of one cluster. Two clusters share none,
// though one was restored from the other, or their instances have the same names.
func (f *IndexFacts) clustered(other *IndexFacts) bool {
	return slices.ContainsFunc(f.Readers, func(s string) bool { return slices.Contains(other.Readers, s) })
}

// MissReplicas records that the servers that read beside this one could not be listed, which holds back every DROP.
func (f *IndexFacts) MissReplicas(gap *dbselectv1.ReportGap) {
	gap.SetStep(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_REPLICA)
	f.Gap(gap)
	f.unlisted = "The servers that read beside this one could not be listed: an index read only on one of them looks unused here."
}

// counsel names the other instances of an Aurora cluster, and says how to count them, empty once each was counted.
func (f *IndexFacts) counsel() string {
	if len(f.others) == 0 || f.unlisted != "" || f.uncounted() == "" {
		return ""
	}
	return "Amazon Aurora lists these other instances of this cluster: " + strings.Join(f.others, ", ") +
		". Save a connection to each by its own endpoint, since the cluster's reader endpoint leads to any of them, and check them under Replicas."
}
