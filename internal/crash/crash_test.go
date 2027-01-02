package crash

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// thrown is what f panics with, which a goroutine's would otherwise end the test binary by.
func thrown(t *testing.T, f func()) (p *Panic) {
	t.Helper()
	defer func() {
		p, _ = recover().(*Panic)
		if p == nil {
			t.Error("no panic came back")
		} else if !strings.Contains(string(p.Stack), "crash_test.go") {
			t.Errorf("its stack is not the goroutine's:\n%s", p.Stack)
		}
	}()
	f()
	return nil
}

func TestGroup(t *testing.T) {
	var none []int
	g, ctx := WithContext(t.Context())
	g.Go(func() error {
		<-ctx.Done()
		return ctx.Err()
	})
	g.Go(func() error { return fmt.Errorf("at %d", none[0]) })
	if p := thrown(t, func() { _ = g.Wait() }); p != nil && !strings.Contains(p.Error(), "index out of range") {
		t.Error(p)
	}
	g, _ = WithContext(t.Context())
	want := errors.New("refused")
	g.Go(func() error { return want })
	if err := g.Wait(); err != want {
		t.Error(err)
	}
}

func TestWaitGroup(t *testing.T) {
	stopped := make(chan struct{})
	w := WaitGroup{Stop: func() { close(stopped) }}
	w.Go(func() { <-stopped })
	w.Go(func() { panic("a") })
	if p := thrown(t, w.Wait); p != nil && p.Value != "a" {
		t.Error(p)
	}
}

func TestRethrown(t *testing.T) {
	var outer error
	func() {
		defer Caught(&outer)
		var err error
		func() {
			defer Caught(&err)
			panic("a")
		}()
		_ = Rethrown(fmt.Errorf("while it read: %w", err))
	}()
	// Caught again, it is the one panic still, with the stack it began with.
	if p := (*Panic)(nil); !errors.As(outer, &p) || p.Value != "a" {
		t.Errorf("%#v", outer)
	}
	if err := errors.New("b"); Rethrown(err) != err {
		t.Error("an error that was no panic is another")
	}
}

func TestGo(t *testing.T) {
	told := make(chan *Panic, 1)
	Tell(func(p *Panic) { told <- p })
	defer report.Store(nil)
	done := make(chan struct{})
	Go(func() {
		defer close(done)
		panic("a")
	})
	<-done
	if p := <-told; p.Value != "a" {
		t.Error(p)
	}
}

// A goroutine the packages start by themselves would end the app with its panic.
func TestGuarded(t *testing.T) {
	bare := regexp.MustCompile(`(?m)^\s*go (func\b|[\w.]+\()|\bsync\.WaitGroup\b|"golang.org/x/sync/errgroup"`)
	// A server that no longer answers is worse than one that ended.
	own := []string{"../crash", "../server", "../engine/enginetest", "../sshtest"}
	err := filepath.WalkDir("..", func(path string, e fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case e.IsDir() && slices.Contains(own, filepath.ToSlash(path)):
			return filepath.SkipDir
		case e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go"):
			return nil
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, at := range bare.FindAllIndex(text, -1) {
			t.Errorf("%s:%d starts a goroutine without this package", path, 1+bytes.Count(text[:at[1]], []byte("\n")))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
