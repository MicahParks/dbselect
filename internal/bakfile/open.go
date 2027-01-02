package bakfile

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
)

// Options are how a backup is opened.
type Options struct {
	// Certificates open what is encrypted.
	Certificates []*Certificate
	// Set picks a backup set of the files, by its place in Database.Sets, from 1. 0 is the latest.
	Set int
	// Beside looks beside the files for those the backup lacks: the others it is striped over, and the full backup a
	// differential one is based on.
	Beside bool
}

// backup is a backup set with every file it is striped over.
type backup struct {
	*Set
	stripes []*Set
}

// broke marks a backup that turns out not to be read.
func (b *backup) broke(err error) {
	b.broken, b.Damaged = err, ofSet(err)
}

// same reports another file's part of a striped backup. What is damaged at its start gives no id of its own, and is
// known by its place alone.
func (b *backup) same(s *Set) bool {
	if b.media != s.media || b.Position != s.Position {
		return false
	}
	return b.id == s.id || b.media != GUID{} && (b.unnamed() || s.unnamed())
}

// unnamed is a set that is too damaged to say what it is of.
func (s *Set) unnamed() bool { return s.broken != nil && s.id == GUID{} }

func (b *backup) whole() bool { return len(b.stripes) == b.Families }

func (b *backup) cut() bool {
	return slices.ContainsFunc(b.stripes, func(s *Set) bool { return s.Cut })
}

func closeAll(files []*media) {
	for _, f := range files {
		_ = f.file.Close()
	}
}

func readFiles(ctx context.Context, paths []string, certificates []*Certificate) (files []*media, sets []*backup, err error) {
	defer func() {
		if err != nil {
			closeAll(files)
			files = nil
		}
	}()
	for _, path := range paths {
		f, err := openMedia(path)
		if err != nil {
			return files, nil, err
		}
		m, err := readMedia(ctx, f, certificates)
		if err != nil {
			_ = f.file.Close()
			if path == paths[0] {
				return files, nil, err
			}
			return files, nil, fmt.Errorf("%s: %w", path, err)
		}
		files = append(files, m)
	}
	for _, f := range files {
		for _, s := range f.sets {
			i := slices.IndexFunc(sets, func(b *backup) bool { return b.same(s) })
			if i < 0 {
				sets = append(sets, &backup{Set: s, stripes: []*Set{s}})
				continue
			}
			b := sets[i]
			if slices.ContainsFunc(b.stripes, func(o *Set) bool { return o.Family == s.Family }) {
				if s.Families == 1 || s.Path == b.Path {
					return files, nil, fmt.Errorf("%s and %s are the same backup", b.Path, s.Path)
				}
				return files, nil, fmt.Errorf("%s is the same part of a striped backup as another of the files", s.Path)
			}
			b.stripes = append(b.stripes, s)
			slices.SortFunc(b.stripes, func(x, y *Set) int { return cmp.Compare(x.Family, y.Family) })
			b.Set = b.stripes[max(slices.IndexFunc(b.stripes, func(s *Set) bool { return !s.unnamed() }), 0)]
		}
	}
	for _, b := range sets {
		b.Cut = b.cut()
		for _, s := range b.stripes {
			if s.broken != nil && len(b.stripes) > 1 {
				b.broke(fmt.Errorf("%s: %w", s.Path, s.broken))
				break
			}
		}
	}
	slices.SortStableFunc(sets, earlier)
	return files, sets, nil
}

// earlier puts backups in the order they were taken. Their times are whole seconds, in which a small database's full
// backup and the differential after it may both begin and end.
func earlier(a, b *backup) int {
	place := 0
	if a.Path == b.Path {
		place = cmp.Compare(a.Position, b.Position)
	}
	return cmp.Or(a.Started.Compare(b.Started), place, a.Finished.Compare(b.Finished), a.last.compare(b.last))
}

// Open reads what the backup in files holds of its database. A striped backup is all of its files, and a differential
// one its own and the full one's it is based on. Where no set is asked for, one that can't be read gives way to the one
// before it, and says why in Sets.
func Open(ctx context.Context, paths []string, o Options) (_ *Database, err error) {
	files, sets, err := readFiles(ctx, paths, o.Certificates)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			closeAll(files)
		}
	}()
	var picked GUID
	aside := map[GUID]error{}
	for {
		at := o.Set
		if picked != (GUID{}) {
			at = slices.IndexFunc(sets, func(b *backup) bool { return b.id == picked }) + 1
		}
		chosen, err := choose(sets, at)
		if err != nil {
			return nil, err
		}
		layers, err := layered(sets, chosen)
		if lacks, ok := errors.AsType[*lackError](err); ok && o.Beside {
			if more := lacks.beside(ctx, paths, o.Certificates); len(more) > 0 {
				// The files found may hold sets of their own, which move the places of these.
				picked = chosen.id
				closeAll(files)
				paths = append(slices.Clone(paths), more...)
				if files, sets, err = readFiles(ctx, paths, o.Certificates); err != nil {
					return nil, err
				}
				for _, b := range sets {
					if why := aside[b.id]; why != nil && b.broken == nil {
						b.broke(why)
					}
				}
				continue
			}
			if i := slices.IndexFunc(sets, func(b *backup) bool { return b.unnamed() }); i >= 0 && lacks.stripes == nil {
				err = fmt.Errorf("it is a differential backup, and the full one it is based on is not here, or is the one that can't be read: %w", sets[i].broken)
			}
		}
		var d *Database
		if err == nil {
			d, err = openLayers(ctx, layers, chosen, o.Certificates)
		}
		if err != nil {
			if o.Set > 0 || ctx.Err() != nil || !ofSet(err) {
				return nil, err
			}
			chosen.broke(err)
			aside[chosen.id], picked = err, GUID{}
			continue
		}
		for _, b := range sets {
			for _, stripe := range b.stripes {
				if stripe.part != nil {
					stripe.part.hints = nil
				}
			}
		}
		d.Set, d.Sets, d.media, d.layers = chosen.Set, described(sets), files, layers
		d.Chosen = slices.Index(sets, chosen) + 1
		return d, nil
	}
}

func openLayers(ctx context.Context, layers []*backup, chosen *backup, certificates []*Certificate) (*Database, error) {
	store := newPageStore()
	for _, b := range layers {
		store.cut = store.cut || b.cut()
		if err := store.lay(ctx, b); err != nil {
			return nil, err
		}
	}
	if err := store.unlock(certificates, chosen); err != nil {
		return nil, err
	}
	d, err := openDatabase(ctx, store)
	if err != nil {
		if errors.As(err, new(*CutError)) {
			return nil, errCutEarly
		}
		return nil, err
	}
	if chosen.own != d.family && chosen.own != (GUID{}) {
		return nil, damaged("it describes one database, and holds another")
	}
	return d, nil
}

func choose(sets []*backup, at int) (*backup, error) {
	if at > len(sets) || at < 0 {
		return nil, fmt.Errorf("there is no backup set %d in the files", at)
	}
	if at > 0 {
		return sets[at-1], sets[at-1].usable()
	}
	opens := func(b *backup) error {
		if base := baseOf(sets, b); base != nil && b.Kind == Differential {
			return cmp.Or(b.usable(), base.usable())
		}
		return b.usable()
	}
	// One that the file ends in the middle of is opened where there is no other.
	for _, cut := range []bool{false, true} {
		for i := len(sets) - 1; i >= 0; i-- {
			if sets[i].Kind == Log || sets[i].cut() != cut || opens(sets[i]) != nil {
				continue
			}
			latest := sets[i]
			for _, s := range sets {
				// Its time may say otherwise: a server's clock is set back an hour each autumn.
				if s.Kind == Differential && s.base == sets[i].id && (cut || !s.cut()) && opens(s) == nil {
					latest = s
				}
			}
			return latest, nil
		}
	}
	for i := len(sets) - 1; i >= 0; i-- {
		if sets[i].Kind != Log {
			return nil, opens(sets[i])
		}
	}
	if len(sets) == 0 {
		return nil, damaged("it has no backup set")
	}
	return nil, sets[len(sets)-1].usable()
}

// baseOf is the full backup that a differential one is based on, or nil.
func baseOf(sets []*backup, b *backup) *backup {
	if i := slices.IndexFunc(sets, func(f *backup) bool { return f.Kind == Full && f.id == b.base }); i >= 0 {
		return sets[i]
	}
	return nil
}

func (b *backup) usable() error {
	if b.broken != nil {
		return b.broken
	}
	if why := b.Refused(); why != "" {
		return unread("%s", why)
	}
	return nil
}

// layered is what a backup is read from: its own set, over the full one it is based on where it is a differential one.
func layered(sets []*backup, chosen *backup) ([]*backup, error) {
	layers := []*backup{chosen}
	if chosen.Kind == Differential {
		base := baseOf(sets, chosen)
		if base == nil {
			return nil, &lackError{base: chosen.base}
		}
		if err := base.usable(); err != nil {
			return nil, err
		}
		layers = []*backup{base, chosen}
	}
	for _, b := range layers {
		if !b.whole() {
			return nil, &lackError{stripes: b}
		}
	}
	return layers, nil
}

// lay indexes a backup's pages over those before it.
func (s *pageStore) lay(ctx context.Context, b *backup) error {
	var passes [][]*tapeBlock
	for _, stripe := range b.stripes {
		n := 0
		for i := range stripe.part.tape.blocks {
			block := &stripe.part.tape.blocks[i]
			if len(block.data) == 0 {
				continue
			}
			if n == len(passes) {
				passes = append(passes, make([]*tapeBlock, len(b.stripes)))
			}
			passes[n][stripe.Family-1] = block
			n++
		}
	}
	for _, pass := range passes {
		for i, block := range pass {
			if block != nil {
				if err := s.add(ctx, b.stripes[i].part, block.data); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// unlock finds the key of a database that is encrypted itself, whose pages a backup that is not compressed holds as they
// are on the disk.
func (s *pageStore) unlock(certificates []*Certificate, b *backup) error {
	if c := b.part.container; c != nil && c.dek != nil {
		return nil
	}
	p, err := s.read(pageID{1, pageBootAt})
	if err != nil {
		if s.cut {
			return errCutEarly
		}
		return err
	}
	for at := pageHeader; at+28 < len(p); at += 2 {
		if u32(p, at) != 20 {
			continue
		}
		size := int(u32(p, at+24))
		if size != 128 && size != 256 && size != 384 && size != 512 || at+28+size > len(p) || !hasBytes(p[at+4:at+24]) {
			continue
		}
		wrapped, err := readWrapped(p, at)
		if err != nil {
			s.locked = err
			continue
		}
		// A database keeps its key after its encryption is turned off, so what lacks one is told by its pages.
		if key, err := wrapped.unwrap(certificates, true); err == nil {
			s.deks = append(s.deks, key)
		} else if s.locked == nil {
			s.locked = err
		}
		at += 26 + size
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.cached)
	s.order.Init()
	return nil
}

// Cut is whether any of the files it is read from ends too early.
func (d *Database) Cut() bool { return d.store.cut }

// Changed is a ChangedError once a file is no longer the one that was opened.
func (d *Database) Changed() error {
	for _, f := range d.media {
		if err := f.changed(); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the files. Reads under way end with an error.
func (d *Database) Close() {
	if d.closed.Swap(true) {
		return
	}
	closeAll(d.media)
}

func described(sets []*backup) []*Set {
	out := make([]*Set, len(sets))
	for i, b := range sets {
		out[i] = b.Set
	}
	return out
}
