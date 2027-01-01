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
			i := slices.IndexFunc(sets, func(b *backup) bool { return b.media == s.media && b.Position == s.Position && b.id == s.id })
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
			b.Set = b.stripes[0]
		}
	}
	for _, b := range sets {
		b.Cut = b.cut()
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
// one its own and the full one's it is based on.
func Open(ctx context.Context, paths []string, o Options) (_ *Database, err error) {
	var files []*media
	var sets []*backup
	defer func() {
		if err != nil {
			closeAll(files)
		}
	}()
	var chosen *backup
	var layers []*backup
	var picked GUID
	for {
		if files, sets, err = readFiles(ctx, paths, o.Certificates); err != nil {
			return nil, err
		}
		// The files found beside the first may hold sets of their own, which move the places of these.
		if picked != (GUID{}) {
			o.Set = slices.IndexFunc(sets, func(b *backup) bool { return b.id == picked }) + 1
		}
		if chosen, err = choose(sets, o.Set); err != nil {
			return nil, err
		}
		picked = chosen.id
		if layers, err = layered(sets, chosen); err == nil {
			break
		}
		lacks, ok := errors.AsType[*lackError](err)
		if !ok || !o.Beside {
			return nil, err
		}
		more := lacks.beside(ctx, paths, o.Certificates)
		if len(more) == 0 {
			return nil, err
		}
		closeAll(files)
		paths = append(slices.Clone(paths), more...)
	}
	store := newPageStore()
	for _, b := range layers {
		store.cut = store.cut || b.cut()
		if err := store.lay(ctx, b); err != nil {
			return nil, err
		}
	}
	if err := store.unlock(o.Certificates, chosen); err != nil {
		return nil, err
	}
	d, err := openDatabase(ctx, store)
	if err != nil {
		if errors.As(err, new(*CutError)) {
			return nil, errCutEarly
		}
		return nil, err
	}
	d.Set, d.Sets, d.media, d.layers = chosen.Set, described(sets), files, layers
	if chosen.own != d.family && chosen.own != (GUID{}) {
		return nil, damaged("it describes one database, and holds another")
	}
	d.Chosen = slices.Index(sets, chosen) + 1
	return d, nil
}

func choose(sets []*backup, at int) (*backup, error) {
	if at > len(sets) || at < 0 {
		return nil, fmt.Errorf("there is no backup set %d in the files", at)
	}
	if at > 0 {
		return sets[at-1], sets[at-1].usable()
	}
	// One that the file ends in the middle of is opened where there is no other.
	for _, cut := range []bool{false, true} {
		for i := len(sets) - 1; i >= 0; i-- {
			if sets[i].Kind == Log || sets[i].cut() != cut {
				continue
			}
			latest := sets[i]
			for _, s := range sets {
				// Its time may say otherwise: a server's clock is set back an hour each autumn.
				if s.Kind == Differential && s.base == sets[i].id && (cut || !s.cut()) {
					latest = s
				}
			}
			return latest, latest.usable()
		}
	}
	if len(sets) == 0 {
		return nil, damaged("it has no backup set")
	}
	return nil, sets[len(sets)-1].usable()
}

func (b *backup) usable() error {
	if why := b.Refused(); why != "" {
		return unread("%s", why)
	}
	return nil
}

// layered is what a backup is read from: its own set, over the full one it is based on where it is a differential one.
func layered(sets []*backup, chosen *backup) ([]*backup, error) {
	layers := []*backup{chosen}
	if chosen.Kind == Differential {
		i := slices.IndexFunc(sets, func(b *backup) bool { return b.Kind == Full && b.id == chosen.base })
		if i < 0 {
			return nil, &lackError{base: chosen.base}
		}
		if err := sets[i].usable(); err != nil {
			return nil, err
		}
		layers = []*backup{sets[i], chosen}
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
	for _, stripe := range b.stripes {
		stripe.part.hints = nil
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
