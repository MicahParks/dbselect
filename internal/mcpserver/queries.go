package mcpserver

import (
	"context"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/MicahParks/dbselect/internal/config"
)

func (s *Server) addQueryTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_saved_queries",
		Title:       "List saved queries",
		Description: "List the queries dbSelect's owner saved from its SQL editor, for the connections turned on for AI access, and the ones saved for every connection: each one's name, connection, and SQL. Run one with query, or with execute when it writes. The owner saves, changes, and deletes them in dbSelect: no tool does.",
		Annotations: reads("List saved queries"),
	}, s.listSavedQueries)
}

type listSavedQueriesIn struct {
	Connection string `json:"connection,omitempty" jsonschema:"only the queries offered on this connection: its own and every connection's; every connection turned on when left out"`
}

type savedQueryOut struct {
	Name       string `json:"name"`
	Connection string `json:"connection,omitempty" jsonschema:"the connection it was saved for; left out, it is offered on every connection"`
	// Connections are those a query kept in the folder is for.
	Connections []string `json:"connections,omitempty" jsonschema:"the connections a query of dbSelect's folder of files is for"`
	SQL         string   `json:"sql"`
}

type listSavedQueriesOut struct {
	Queries []savedQueryOut `json:"queries"`
}

func (s *Server) listSavedQueries(_ context.Context, _ *mcp.CallToolRequest, in listSavedQueriesIn) (*mcp.CallToolResult, listSavedQueriesOut, error) {
	out := listSavedQueriesOut{Queries: []savedQueryOut{}}
	if in.Connection != "" && !s.offered(in.Connection) {
		return nil, out, notOffered(in.Connection)
	}
	cfg := s.store.Config()
	anyOffered := slices.ContainsFunc(cfg.Connections, func(entry config.Connection) bool { return entry.MCP != "" })
	for _, q := range cfg.SavedQueries {
		switch {
		case q.Across:
			// It names connections a client may not reach, and no tool runs it.
			continue
		case q.Connection == "" && !anyOffered:
			continue
		case q.Connection != "" && (!s.offered(q.Connection) || in.Connection != "" && q.Connection != in.Connection):
			continue
		}
		out.Queries = append(out.Queries, savedQueryOut{Name: q.Name, Connection: q.Connection, SQL: q.SQL})
	}
	for _, q := range s.folder.List().Queries {
		if on := s.offeredOf(q.File, in.Connection); len(on) > 0 {
			out.Queries = append(out.Queries, savedQueryOut{Name: q.Name, Connections: on, SQL: q.SQL})
		}
	}
	return nil, out, nil
}
