package service

import (
	"context"
	"crypto/rand"
	"log/slog"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

// SnippetService keeps the customer's own snippets of the SQL editor in the config file.
type SnippetService struct {
	store *config.Store
	l     *slog.Logger
}

var _ dbselectv1connect.SnippetServiceHandler = (*SnippetService)(nil)

func NewSnippet(store *config.Store, l *slog.Logger) *SnippetService {
	return &SnippetService{store: store, l: l}
}

func (s *SnippetService) ListSnippets(_ context.Context, _ *dbselectv1.ListSnippetsRequest) (*dbselectv1.ListSnippetsResponse, error) {
	snippets := s.store.Config().Snippets
	out := make([]*dbselectv1.Snippet, len(snippets))
	for i, sn := range snippets {
		out[i] = snippetProto(sn)
	}
	return dbselectv1.ListSnippetsResponse_builder{Snippets: out}.Build(), nil
}

func (s *SnippetService) CreateSnippet(ctx context.Context, req *dbselectv1.CreateSnippetRequest) (*dbselectv1.CreateSnippetResponse, error) {
	sn := snippetConfig(req.GetSnippet())
	sn.ID = rand.Text()
	if _, err := s.store.Update(func(c *config.Config) error {
		c.Snippets = append(c.Snippets, sn)
		return nil
	}); err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "snippet created",
		"id", sn.ID,
	)
	return dbselectv1.CreateSnippetResponse_builder{Snippet: snippetProto(sn)}.Build(), nil
}

func (s *SnippetService) UpdateSnippet(ctx context.Context, req *dbselectv1.UpdateSnippetRequest) (*dbselectv1.UpdateSnippetResponse, error) {
	sn := snippetConfig(req.GetSnippet())
	if _, err := s.store.Update(func(c *config.Config) error {
		i := snippetIndex(c.Snippets, sn.ID)
		if i < 0 {
			return errNoSnippet()
		}
		c.Snippets[i] = sn
		return nil
	}); err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "snippet updated",
		"id", sn.ID,
	)
	return dbselectv1.UpdateSnippetResponse_builder{Snippet: snippetProto(sn)}.Build(), nil
}

func (s *SnippetService) DeleteSnippet(ctx context.Context, req *dbselectv1.DeleteSnippetRequest) (*dbselectv1.DeleteSnippetResponse, error) {
	if _, err := s.store.Update(func(c *config.Config) error {
		i := snippetIndex(c.Snippets, req.GetId())
		if i < 0 {
			return errNoSnippet()
		}
		c.Snippets = slices.Delete(c.Snippets, i, i+1)
		return nil
	}); err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "snippet deleted",
		"id", req.GetId(),
	)
	return &dbselectv1.DeleteSnippetResponse{}, nil
}

func snippetIndex(snippets []config.Snippet, id string) int {
	return slices.IndexFunc(snippets, func(sn config.Snippet) bool { return sn.ID == id })
}

func errNoSnippet() *connect.Error {
	return connect.NewError(connect.CodeNotFound, "no snippet has that id")
}

func snippetConfig(sn *dbselectv1.Snippet) config.Snippet {
	out := config.Snippet{ID: sn.GetId(), Letters: strings.TrimSpace(sn.GetLetters()), Name: strings.TrimSpace(sn.GetName()), SQL: sn.GetSql()}
	for _, e := range sn.GetEngines() {
		out.Engines = append(out.Engines, engine.Name(e))
	}
	return out
}

func snippetProto(sn config.Snippet) *dbselectv1.Snippet {
	b := dbselectv1.Snippet_builder{Id: proto.String(sn.ID), Letters: proto.String(sn.Letters), Name: proto.String(sn.Name), Sql: proto.String(sn.SQL)}
	for _, name := range sn.Engines {
		if e, ok := engine.ByName(name); ok {
			b.Engines = append(b.Engines, e)
		}
	}
	return b.Build()
}
