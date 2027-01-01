package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// Traits is what the client needs to know about an engine before a connection is open.
type Traits struct {
	Engine dbselectv1.Engine
	// Name is the engine as a person names it.
	Name string
	// Rank is the engine's place in DB-Engines' ranking when its work item was taken up.
	Rank int
	// Versions are the server versions its suite runs against, or the library's for a file.
	Versions []string
	// RequestedAs is the engine a request names to reach this one, where it is not the engine itself.
	RequestedAs dbselectv1.Engine
	// File reports an engine that opens a file, with no host, user, TLS, or SSH tunnel.
	File bool
	// Files reports an engine that opens the customer's own data files, Params.Files, in place of a database. It is
	// no database engine, and the docs' table leaves it out.
	Files bool
	// FilePassword reports an engine whose file may ask for a password, Params.Password, and is read on this machine
	// alone. It only reads what another product makes, so the docs' table leaves it out.
	FilePassword bool
	// Kerberos reports an engine that signs in with Kerberos as well as a password, Params.Kerberos: over each of its
	// protocols that takes it, on an engine with protocols (KerberosOver).
	Kerberos bool
	// KerberosUsername reports an engine whose Kerberos sign-in names a database user too, the principal's name
	// without its realm where Params.Username is empty: PostgreSQL's role.
	KerberosUsername bool
	// KerberosServicePrincipal is the server's principal the engine derives, a pattern of <host> and <port>, which
	// Params.Kerberos.ServicePrincipal overrides; empty where the server names its own.
	KerberosServicePrincipal string
	// JWT reports an engine that signs in with a JSON Web Token as well as a password: Params.JWT.
	JWT bool
	// ClientCertificate reports an engine that presents Params.ClientCertificate under TLS.
	ClientCertificate bool
	// Anonymous reports an engine whose server may be reached with no login: MongoDB's without access control,
	// Elasticsearch's and OpenSearch's without security.
	Anonymous bool
	// Language is what the engine's console takes where it is not SQL, as an AI client is told it.
	Language string
	// APIKey reports an engine that signs in with an API key as well as a password: Params.APIKey.
	APIKey bool
	// Pooler reports an engine reached through a connection pooler in transaction mode as well as directly:
	// Params.Pooler.
	Pooler      bool
	DefaultPort uint32
	// TLSPort is the port under a TLS mode but the first, where it is not DefaultPort; a protocol's ports replace
	// both.
	TLSPort  uint32
	TLSModes []string
	// TLSNote says what the TLS modes are where they are not TLS: Firebird's wire encryption.
	TLSNote string
	// EditorDialect names CodeMirror's SQL dialect, FormatDialect sql-formatter's; empty is no Format.
	EditorDialect string
	FormatDialect string
	// ExplainAnalyze reports an engine whose EXPLAIN also runs the statement and reports what it did:
	// ExplainMode ANALYZE, which needs CAPABILITY_EXPLAIN.
	ExplainAnalyze bool
	// Support declares every Capability once, which the engine's suite holds to the interfaces its DB implements.
	Support []Support
	// CreateOptions are New table's settings beyond its columns and key, which PlanCreate reads from the spec.
	CreateOptions []*dbselectv1.CreateOption
	// Protocols are the values Params.Protocol takes, the default first: none on an engine with one.
	Protocols []*dbselectv1.Protocol
	// ClientCommands are the commands of the engine's own client that the SQL editor completes.
	ClientCommands []sqlsplit.Help
	// Dump is what the dialog of a dump and a restore offers, on an engine with CAPABILITY_DUMP_RESTORE.
	Dump *dbselectv1.DumpTraits
}

// Protocol is the one of t's protocols that name picks, the first where name is empty; nil where t has none or
// none is name.
func (t Traits) Protocol(name string) *dbselectv1.Protocol {
	for _, p := range t.Protocols {
		if name == "" || p.GetName() == name {
			return p
		}
	}
	return nil
}

// KerberosOver reports a Kerberos sign-in over protocol: on an engine with protocols, only over one that takes it.
func (t Traits) KerberosOver(protocol string) bool {
	return t.Kerberos && (len(t.Protocols) == 0 || t.Protocol(protocol).GetKerberos())
}

// Port is the port a server is reached on where none is given: the protocol's where t has protocols, else the
// engine's, under a TLS mode but the first its TLS port.
func (t Traits) Port(protocol, tlsMode string) uint32 {
	port, tlsPort := t.DefaultPort, t.TLSPort
	if p := t.Protocol(protocol); p != nil {
		port, tlsPort = p.GetDefaultPort(), p.GetTlsPort()
	}
	if tlsMode != "" && len(t.TLSModes) > 0 && tlsMode != t.TLSModes[0] && tlsPort != 0 {
		return tlsPort
	}
	return port
}

// Support is how much of a capability an engine has.
type Support struct {
	Capability dbselectv1.Capability
	Level      dbselectv1.Support
	// Note says why: required where the level is partial or not applicable.
	Note string
}

// capabilities are what an engine's DB implements, in the enum's order.
var capabilities = []struct {
	capability dbselectv1.Capability
	has        func(DB) bool
}{
	{dbselectv1.Capability_CAPABILITY_EXPLAIN, is[Explainer]},
	{dbselectv1.Capability_CAPABILITY_ACTIVITY, is[ActivityLister]},
	{dbselectv1.Capability_CAPABILITY_CASCADE_DELETE, is[CascadeDeleter]},
	{dbselectv1.Capability_CAPABILITY_OTHER_DATABASES, is[DatabaseLister]},
	{dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, is[ColumnAlterer]},
	{dbselectv1.Capability_CAPABILITY_ALTER_KEYS, is[KeyAlterer]},
	{dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL, is[TransactionalDDL]},
	{dbselectv1.Capability_CAPABILITY_EDIT, is[Editor]},
	{dbselectv1.Capability_CAPABILITY_IMPORT, is[Importer]},
	{dbselectv1.Capability_CAPABILITY_CREATE_TABLE, is[TableCreator]},
	{dbselectv1.Capability_CAPABILITY_ALTER_TABLE, is[TableAlterer]},
	{dbselectv1.Capability_CAPABILITY_DROP_TABLE, is[TableDropper]},
	{dbselectv1.Capability_CAPABILITY_TRANSACTIONS, is[Transactional]},
	{dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, is[ReadOnlyQuerier]},
	{dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, is[ReadOnlySessions]},
	{dbselectv1.Capability_CAPABILITY_CANCEL_QUERY, is[QueryCanceller]},
	{dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION, is[SessionTerminator]},
	{dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, is[ForeignKeyAlterer]},
	{dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, is[CheckAlterer]},
	{dbselectv1.Capability_CAPABILITY_CREATE_INDEX, is[IndexCreator]},
	{dbselectv1.Capability_CAPABILITY_RENAME_TABLE, is[TableRenamer]},
	{dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN, is[LoginScripter]},
	{dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS, is[CommentAlterer]},
	{dbselectv1.Capability_CAPABILITY_ALTER_VIEWS, is[ViewAlterer]},
	{dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS, is[TriggerAlterer]},
	{dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS, is[TriggerDisabler]},
	{dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES, is[SequenceAlterer]},
	{dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, is[SchemaDiagrammer]},
	{dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE, is[SchemaComparer]},
	{dbselectv1.Capability_CAPABILITY_DUMP_RESTORE, is[DumpRestorer]},
	{dbselectv1.Capability_CAPABILITY_LOCK_WAITS, is[LockWaitLister]},
	{dbselectv1.Capability_CAPABILITY_DATA_COMPARE, is[DataSource]},
	{dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT, is[SchemaDocumenter]},
	{dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT, is[ImpactAssessor]},
	{dbselectv1.Capability_CAPABILITY_SERVER_JOBS, is[JobKeeper]},
	{dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB, is[JobRunner]},
	{dbselectv1.Capability_CAPABILITY_CONVERT, is[Converter]},
	{dbselectv1.Capability_CAPABILITY_TEST_DATA, is[Filler]},
	{dbselectv1.Capability_CAPABILITY_ROUTINES, is[RoutineReader]},
	{dbselectv1.Capability_CAPABILITY_RUN_ROUTINES, is[RoutineRunner]},
	{dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES, is[RoutineAlterer]},
	{dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS, is[ParameterBinder]},
	{dbselectv1.Capability_CAPABILITY_INDEX_REPORT, is[IndexReporter]},
	{dbselectv1.Capability_CAPABILITY_DEPENDENCIES, is[DependencyReader]},
	{dbselectv1.Capability_CAPABILITY_RUN_ON_MANY, is[ManyRunner]},
	{dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES, is[Debugger]},
}

// Lacking is a DB that leaves out some of what its methods say it has, as a file on a server is not dumped.
type Lacking interface {
	Lacks(capability dbselectv1.Capability) bool
}

func is[T any](db DB) bool {
	_, ok := db.(T)
	return ok
}

// Capabilities reads what db implements, so an engine cannot report a capability it does not have.
func Capabilities(db DB) []dbselectv1.Capability {
	var out []dbselectv1.Capability
	lacking, _ := db.(Lacking)
	for _, c := range capabilities {
		if c.has(db) && (lacking == nil || !lacking.Lacks(c.capability)) {
			out = append(out, c.capability)
		}
	}
	return out
}

// Has reports a capability db implements.
func Has(db DB, capability dbselectv1.Capability) bool {
	return slices.Contains(Capabilities(db), capability)
}

func Full(c dbselectv1.Capability, note string) Support {
	return Support{Capability: c, Level: dbselectv1.Support_SUPPORT_FULL, Note: note}
}

func Partial(c dbselectv1.Capability, note string) Support {
	return Support{Capability: c, Level: dbselectv1.Support_SUPPORT_PARTIAL, Note: note}
}

func None(c dbselectv1.Capability, note string) Support {
	return Support{Capability: c, Level: dbselectv1.Support_SUPPORT_NONE, Note: note}
}

func NotApplicable(c dbselectv1.Capability, note string) Support {
	return Support{Capability: c, Level: dbselectv1.Support_SUPPORT_NOT_APPLICABLE, Note: note}
}

// TierTwo is a capability a Tier 2 engine does not have yet: a feature opened from 2026-11-26 on is built on
// Tier 1 first.
func TierTwo(c dbselectv1.Capability) Support {
	return None(c, "not yet built for this database")
}

// NoDumpTool is the dump and restore of an engine whose own tools the app does not run.
func NoDumpTool() Support {
	return None(dbselectv1.Capability_CAPABILITY_DUMP_RESTORE, "no native tool is wrapped for this database")
}

// Objects are the schema editor's comments, views, triggers, and sequences, which a Tier 2 engine declares
// with TierTwo.
var Objects = []dbselectv1.Capability{
	dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS,
	dbselectv1.Capability_CAPABILITY_ALTER_VIEWS,
	dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS,
	dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS,
	dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES,
}

// supported is a level at which the engine has the capability.
func supported(level dbselectv1.Support) bool {
	return level == dbselectv1.Support_SUPPORT_FULL || level == dbselectv1.Support_SUPPORT_PARTIAL
}

// declared is a declaration's entry for a capability, none where it names none.
func declared(t Traits, capability dbselectv1.Capability) Support {
	for _, s := range t.Support {
		if s.Capability == capability {
			return s
		}
	}
	return None(capability, "")
}

// CheckDeclaration reports where traits' declaration and what db implements disagree: every capability declared
// once, full or partial exactly where db implements it, and create options the dialog can draw. db may be a nil
// pointer of the engine's DB type.
func CheckDeclaration(t Traits, db DB) error {
	seen := make(map[dbselectv1.Capability]bool)
	for _, s := range t.Support {
		if seen[s.Capability] {
			return fmt.Errorf("%s: %s is declared twice", t.Engine, s.Capability)
		}
		seen[s.Capability] = true
		if s.Level == dbselectv1.Support_SUPPORT_UNSPECIFIED {
			return fmt.Errorf("%s: %s has no level", t.Engine, s.Capability)
		}
		if (s.Level == dbselectv1.Support_SUPPORT_PARTIAL || s.Level == dbselectv1.Support_SUPPORT_NOT_APPLICABLE) && s.Note == "" {
			return fmt.Errorf("%s: %s is %s with no note", t.Engine, s.Capability, s.Level)
		}
	}
	var errs []error
	for _, c := range capabilities {
		if !seen[c.capability] {
			errs = append(errs, fmt.Errorf("%s: %s is not declared", t.Engine, c.capability))
			continue
		}
		level := declared(t, c.capability).Level
		if has := c.has(db); supported(level) != has {
			errs = append(errs, fmt.Errorf("%s: %s is declared %s, and the DB implements it: %v", t.Engine, c.capability, level, has))
		}
	}
	if t.ExplainAnalyze && !supported(declared(t, dbselectv1.Capability_CAPABILITY_EXPLAIN).Level) {
		errs = append(errs, fmt.Errorf("%s: ExplainAnalyze without EXPLAIN", t.Engine))
	}
	errs = append(errs, checkCreateOptions(t), checkDump(t))
	return errors.Join(errs...)
}

// checkDump holds the dialog's dump traits to the declaration: formats exactly where the engine dumps, each with
// an extension, and no switch twice for one side.
func checkDump(t Traits) error {
	dumps := supported(declared(t, dbselectv1.Capability_CAPABILITY_DUMP_RESTORE).Level)
	if dumps != (len(t.Dump.GetFormats()) > 0) {
		return fmt.Errorf("%s: DUMP_RESTORE is declared %v and its traits name %d formats", t.Engine, dumps, len(t.Dump.GetFormats()))
	}
	for _, f := range t.Dump.GetFormats() {
		if f.GetId() == "" || f.GetLabel() == "" || !strings.HasPrefix(f.GetExtension(), ".") {
			return fmt.Errorf("%s: the dump format %q needs an id, a label, and an extension", t.Engine, f.GetId())
		}
	}
	seen := make(map[string]bool)
	for _, s := range t.Dump.GetSwitches() {
		key := fmt.Sprint(s.GetId(), s.GetRestore())
		if s.GetId() == "" || s.GetLabel() == "" || seen[key] {
			return fmt.Errorf("%s: the dump switch %q has no label or is declared twice", t.Engine, s.GetId())
		}
		seen[key] = true
	}
	return nil
}
