package enginetest

import (
	"context"

	"github.com/MicahParks/dbselect/internal/engine"
)

// Bare is a driver whose databases have the core alone, every capability declared none: an engine with nothing
// beyond the core, for what the service and the MCP server refuse it.
type Bare struct{ engine.Driver }

func (b Bare) Traits() []engine.Traits {
	traits := b.Driver.Traits()
	for i := range traits {
		support := make([]engine.Support, len(traits[i].Support))
		for j, s := range traits[i].Support {
			support[j] = engine.None(s.Capability, "")
		}
		traits[i].Support = support
		traits[i].FormatDialect = ""
		traits[i].ExplainAnalyze = false
	}
	return traits
}

func (b Bare) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	db, err := b.Driver.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	return bareDB{db}, nil
}

// bareDB embeds the interface, so only the core's methods are its own.
type bareDB struct{ engine.DB }

func (d bareDB) Console(ctx context.Context) (engine.Console, error) {
	console, err := d.DB.Console(ctx)
	if err != nil {
		return nil, err
	}
	return bareConsole{console}, nil
}

type bareConsole struct{ engine.Console }
