package postgres

import "github.com/MicahParks/dbselect/internal/engine"

// Types are PostgreSQL's own, for a dump, which has no server to ask.
func Types() engine.ConvertTypes { return &PostgreSQL{DB: &DB{}} }
