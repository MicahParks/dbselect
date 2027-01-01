package enginetest

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Reader is the login of Unheld that can only read.
const Reader = "dbselect_reader"

// Unheld is a driver, by its declaration, whose server cannot hold a statement to reading, as a Galera cluster cannot:
// it runs an AI client's read-only statement as Reader alone. Over opens File for it, and may be SQLite's.
type Unheld struct {
	engine.Driver
	Over engine.Driver
	File string
}

func (u Unheld) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	reads := p.Username == Reader
	db, err := u.Over.Open(ctx, engine.Params{Engine: dbselectv1.Engine_ENGINE_SQLITE, File: u.File, ReadOnly: reads})
	if err != nil {
		return nil, err
	}
	return unheldDB{DB: db, reads: reads, engine: p.Engine}, nil
}

type unheldDB struct {
	engine.DB
	reads  bool
	engine dbselectv1.Engine
}

func (d unheldDB) QueriesReadOnly() {}

func (d unheldDB) HoldsLogin(context.Context) error {
	if d.reads {
		return nil
	}
	return notHeld()
}

func (d unheldDB) Info() engine.Info {
	info := d.DB.Info()
	info.Engine = d.engine
	return info
}

func (d unheldDB) Console(ctx context.Context) (engine.Console, error) {
	console, err := d.DB.Console(ctx)
	return unheldConsole{Console: console, reads: d.reads}, err
}

type unheldConsole struct {
	engine.Console
	reads bool
}

func (c unheldConsole) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	if p.ReadOnly && !p.Vouched && !c.reads {
		return notHeld()
	}
	return c.Console.Execute(ctx, p, send)
}

func notHeld() error {
	return &engine.NotHeldError{Server: "is a stand-in", Login: "it has INSERT on `shop`.*"}
}
