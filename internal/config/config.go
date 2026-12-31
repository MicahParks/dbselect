// Package config holds the app's one config file: its defaults, its rules, and the Store that reads and rewrites it.
package config

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// Config is the config file. A key the file leaves out keeps its Default, and the json tags are the file's keys.
type Config struct {
	// Version is the dbSelect that last used the file, written first. It never goes down: a build refuses a file
	// a later one used.
	Version string `json:"version"`
	// MCPEnabled serves the MCP server at MCPListenAddr, whose host is loopback: it serves its own machine alone.
	MCPEnabled    bool   `json:"mcpEnabled"`
	MCPListenAddr string `json:"mcpListenAddr"`
	// MCPAuth refuses an MCP request that does not carry MCPToken, which is made when the server is first on.
	MCPAuth  bool   `json:"mcpAuth"`
	MCPToken string `json:"mcpToken"`
	// MCPDumpFolder is where the MCP server's dump tool writes, a file under it at a time; empty refuses the tool.
	MCPDumpFolder string `json:"mcpDumpFolder"`
	// ToolPaths name a database's own tool by its full path, in place of the search: "pg_dump" to its path.
	ToolPaths map[string]string `json:"toolPaths"`

	SessionIdleTimeout   Duration `json:"sessionIdleTimeout"`
	SessionSweepInterval Duration `json:"sessionSweepInterval"`
	ConnectTimeout       Duration `json:"connectTimeout"`
	// QueryTimeout bounds catalog, browsing, and edit requests. ExecuteQuery is bounded by cancellation instead.
	QueryTimeout Duration `json:"queryTimeout"`
	// TransactionIdleTimeout rolls back a query tab's transaction that has had no request for that long.
	TransactionIdleTimeout Duration `json:"transactionIdleTimeout"`
	// PoolSize caps the server connections one open connection holds, besides its query tabs' consoles.
	PoolSize        int32  `json:"poolSize"`
	DefaultPageSize uint32 `json:"defaultPageSize"`
	MaxPageSize     uint32 `json:"maxPageSize"`
	MaxQueryRows    int    `json:"maxQueryRows"`
	// ExactCountThreshold is the planner estimate below which a table's rows are counted exactly.
	ExactCountThreshold uint64 `json:"exactCountThreshold"`
	// CompleteSnippets, CompleteStar, and CompleteJoins are what the SQL editor's completion offers beside names:
	// snippets, a star's columns, and joins from foreign keys.
	CompleteSnippets bool `json:"completeSnippets"`
	CompleteStar     bool `json:"completeStar"`
	CompleteJoins    bool `json:"completeJoins"`
	// ConfirmNoWhere asks before an UPDATE or a DELETE with no WHERE runs from the app's window.
	ConfirmNoWhere bool `json:"confirmNoWhere"`
	// SnippetsOff names the built-in snippets that are not offered, by their letters.
	SnippetsOff     []string     `json:"snippetsOff"`
	ShutdownTimeout Duration     `json:"shutdownTimeout"`
	Connections     []Connection `json:"connections"`
	// Charts are the charts a customer saved. One not saved is held by the chart package, in memory.
	Charts []Chart `json:"charts"`
	// Dashboards are the dashboards a customer saved, each holding saved charts alone.
	Dashboards []Dashboard `json:"dashboards"`
	// SavedQueries are the queries a customer saved from the SQL editor.
	SavedQueries []SavedQuery `json:"savedQueries"`
	// DatabaseLists are the lists of databases a customer runs one query on.
	DatabaseLists []DatabaseList `json:"databaseLists"`
	// Snippets are the customer's own snippets of the SQL editor. The built-in ones are the editor's.
	Snippets []Snippet `json:"snippets"`
	// SavedFolder keeps saved queries, charts, and dashboards as files, in place of their keys above: the folder package
	// reads and writes it. It is this machine's own path, so no export carries it and no import sets it. Empty is none.
	SavedFolder string  `json:"savedFolder"`
	License     License `json:"license"`
	// Reporting is the customer's answer to the reporting screen: each copy's own, so no export carries it.
	Reporting Reporting `json:"reporting"`
}

// Duration is a time.Duration the file writes as Go does, without its zero units: "30s", "5m", "1h30m".
type Duration time.Duration

// Std is the duration as the standard library takes one.
func (d Duration) Std() time.Duration {
	return time.Duration(d)
}

func (d Duration) String() string {
	s := d.Std().String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.String())
}

func (d *Duration) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return errors.New(`must be a duration string such as "30s", "5m", or "1h"`)
	}
	parsed, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("%q is not a valid duration", s)
	}
	*d = Duration(parsed)
	return nil
}

// IsLoopback reports whether a host, with or without a port, names this machine alone.
func IsLoopback(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// startOnly is what the app takes from the config when it starts and never reads again.
type startOnly struct {
	SessionSweepInterval Duration
}

func (c Config) startOnly() startOnly {
	return startOnly{
		SessionSweepInterval: c.SessionSweepInterval,
	}
}

// NewMCPToken is a token an MCP client cannot guess: 32 random bytes.
func NewMCPToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func Default() Config {
	return Config{
		MCPListenAddr:          "localhost:7432",
		MCPAuth:                true,
		SessionIdleTimeout:     Duration(time.Hour),
		SessionSweepInterval:   Duration(time.Minute),
		ConnectTimeout:         Duration(10 * time.Second),
		QueryTimeout:           Duration(2 * time.Minute),
		TransactionIdleTimeout: Duration(15 * time.Minute),
		PoolSize:               4,
		DefaultPageSize:        25,
		MaxPageSize:            1000,
		MaxQueryRows:           10000,
		ExactCountThreshold:    100000,
		ShutdownTimeout:        Duration(10 * time.Second),
		CompleteSnippets:       true,
		CompleteStar:           true,
		CompleteJoins:          true,
		ConfirmNoWhere:         true,
	}
}
