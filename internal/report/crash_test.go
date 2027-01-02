package report

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/crash"
)

// secret is what a panic's value, a frame's arguments, and the log may hold, which no report may.
const secret = "SELECT card_number FROM customers WHERE name = 'Ada'"

// crashChild is the test binary run again as a binary that crashes: it opens the folder beside dir's config,
// arms the crash output, and panics on a goroutine of its own, as kind says.
func crashChild(dir, kind string) {
	store := config.New(filepath.Join(dir, "config.json"), config.Default())
	tail := Tail(slog.DiscardHandler)
	r := newReports(store, tail, slog.New(tail), time.Now, buildOf("1.0.0", time.Time{}), currentPlatform())
	r.open()
	if err := r.Capture(); err != nil {
		panic(err)
	}
	slog.New(tail).InfoContext(context.Background(), "connected", "engine", "postgresql", "host", secret)
	go crashWith(secret, kind)
	select {}
}

//go:noinline
func crashWith(sql, kind string) {
	switch kind {
	case "runtime":
		var rows []string
		_ = rows[len(sql)]
	default:
		panic(errors.New(sql))
	}
}

func TestFatal(t *testing.T) {
	tests := map[string]struct {
		kind    string
		message string
	}{
		"a runtime error keeps its words": {kind: "runtime", message: fmt.Sprintf("panic: runtime error: index out of range [%d] with length 0", len(secret))},
		"any other value is withheld":     {kind: "value", message: "panic: withheld"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command(os.Args[0], "-test.run=^$")
			cmd.Env = append(os.Environ(), "DBSELECT_TEST_CRASH_DIR="+dir, "DBSELECT_TEST_CRASH="+tt.kind)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("the child exited %v: %s", err, stderr.String())
			}
			if !strings.Contains(stderr.String(), "goroutine ") {
				t.Fatalf("the crash left standard error without its stack: %s", stderr.String())
			}
			store := config.New(filepath.Join(dir, "config.json"), config.Default())
			r := reopen(t, store, &clock{t: time.Now()})
			crashes := r.Crashes()
			if len(crashes) != 1 {
				t.Fatalf("crashes = %v", crashes)
			}
			report := crashes[0].GetReport()
			if report.GetKind() != reportv1.CrashKind_CRASH_KIND_FATAL || report.GetMessage() != tt.message {
				t.Fatalf("kind %v, message %q", report.GetKind(), report.GetMessage())
			}
			if !strings.Contains(report.GetStack(), "goroutine ") || !strings.Contains(report.GetStack(), "report.crashWith(...)") {
				t.Fatalf("stack:\n%s", report.GetStack())
			}
			if report.GetBuild_().GetVersion() != "1.0.0" || report.GetUptime().AsDuration() < 0 || report.GetPlatform().GetOs() == "" {
				t.Fatalf("report = %v", report)
			}
			if lines := strings.Join(report.GetLogLines(), "\n"); !strings.Contains(lines, "connected engine=postgresql host=…") {
				t.Fatalf("log lines: %s", lines)
			}
			everything, err := marshal.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(everything), "card_number") {
				t.Fatalf("the report holds the secret:\n%s", everything)
			}
			if len(r.Items()) != 1 {
				t.Fatalf("an unanswered screen queued %d items, want the crash waiting", len(r.Items()))
			}
		})
	}
}

func TestCollect(t *testing.T) {
	t.Run("the shell's exit.json makes an EXITED report", func(t *testing.T) {
		r, c := folder(t, answered)
		if err := os.WriteFile(r.path("crashes", exitFile), []byte(`{"time":"2026-11-26T14:13:07Z","code":null,"signal":"SIGKILL"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		r = reopen(t, r.store, c)
		crashes := r.Crashes()
		if len(crashes) != 1 {
			t.Fatalf("crashes = %v", crashes)
		}
		report := crashes[0].GetReport()
		if report.GetKind() != reportv1.CrashKind_CRASH_KIND_EXITED || report.GetSignal() != "SIGKILL" || report.GetMessage() != "ended by SIGKILL" || report.GetUptime().AsDuration() != 10*time.Minute {
			t.Fatalf("report = %v", report)
		}
		if _, err := os.Stat(r.path("crashes", exitFile)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("exit.json was kept, to be reported again")
		}
		if !crashes[0].GetQueued() {
			t.Fatal("the crash did not wait to be sent")
		}
	})

	t.Run("a header alone, as a power loss leaves, makes none", func(t *testing.T) {
		r, c := folder(t, answered)
		r = reopen(t, r.store, c)
		r = reopen(t, r.store, c)
		if len(r.Crashes()) != 0 {
			t.Fatalf("crashes = %v", r.Crashes())
		}
	})

	t.Run("the last run's log is kept as the previous one", func(t *testing.T) {
		r, c := folder(t, answered)
		slog.New(r.tail).InfoContext(t.Context(), "first run")
		r = newReports(r.store, Tail(slog.DiscardHandler), slog.New(slog.DiscardHandler), c.now, r.build, r.platform)
		r.open()
		if lines := lastLines(r.path("log", "previous.txt")); len(lines) != 1 || !strings.HasSuffix(lines[0], "INFO first run") {
			t.Fatalf("previous = %q", lines)
		}
	})
}

func TestRecovered(t *testing.T) {
	r, c := folder(t, answered)
	func() {
		defer func() { r.Recovered(recover(), "/dbselect.v1.DbSelectService/GetRows") }()
		panic(errors.New(secret))
	}()
	func() {
		defer func() { r.Recovered(recover(), "tools/call") }()
		bump(nil)
	}()
	crashes := r.Crashes()
	if len(crashes) != 2 {
		t.Fatalf("crashes = %v", crashes)
	}
	runtimeErr, withheld := crashes[0].GetReport(), crashes[1].GetReport()
	if withheld.GetMessage() != "withheld (*errors.errorString)" || withheld.GetProcedure() != "/dbselect.v1.DbSelectService/GetRows" || withheld.GetKind() != reportv1.CrashKind_CRASH_KIND_RECOVERED {
		t.Fatalf("report = %v", withheld)
	}
	if runtimeErr.GetMessage() != "panic: assignment to entry in nil map" || !strings.Contains(runtimeErr.GetStack(), "TestRecovered") {
		t.Fatalf("report = %v", runtimeErr)
	}

	t.Run("five a UTC day are queued, the rest kept here", func(t *testing.T) {
		for range 4 {
			func() {
				defer func() { r.Recovered(recover(), "/x") }()
				panic("again")
			}()
		}
		if len(r.Crashes()) != 6 || kinds(r.Items())[kindCrash] != 5 {
			t.Fatalf("%d crashes, %d queued", len(r.Crashes()), kinds(r.Items())[kindCrash])
		}
		c.add(24 * time.Hour)
		func() {
			defer func() { r.Recovered(recover(), "/x") }()
			panic("the next day")
		}()
		if kinds(r.Items())[kindCrash] != 6 {
			t.Fatal("the next day's crash was not queued")
		}
	})

	t.Run("answered off, a crash is kept here alone", func(t *testing.T) {
		answer(t, r, config.Reporting{UsageAnalytics: true, Chosen: answered.Chosen})
		r.Apply()
		if kinds(r.Items())[kindCrash] != 0 {
			t.Fatal("Crash reports off left crashes waiting")
		}
		func() {
			defer func() { r.Recovered(recover(), "/x") }()
			panic("off")
		}()
		if kinds(r.Items())[kindCrash] != 0 || len(r.Crashes()) != 8 {
			t.Fatalf("%d crashes, %d queued", len(r.Crashes()), kinds(r.Items())[kindCrash])
		}
	})

	t.Run("a dismissed crash stays, marked", func(t *testing.T) {
		id := r.Crashes()[0].GetId()
		if err := r.Dismiss(id); err != nil {
			t.Fatal(err)
		}
		if !r.Crashes()[0].GetDismissed() || r.Crashes()[1].GetDismissed() {
			t.Fatal("the dismissal was not kept")
		}
		if err := r.Dismiss("gone"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("dismissing what is not kept: %v", err)
		}
	})
}

func bump(counts map[string]int) {
	counts["x"]++
}

func TestRecover(t *testing.T) {
	r, _ := folder(t, answered)
	handler := r.Recover(func(context.Context, connect.Spec, connect.ServerStream) error {
		panic(errors.New(secret))
	})
	err := handler(t.Context(), connect.Spec{Procedure: "/dbselect.v1.DbSelectService/GetRows"}, nil)
	if connect.CodeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), "a crash report was saved") {
		t.Fatalf("err = %v", err)
	}
	if len(r.Crashes()) != 1 || r.Crashes()[0].GetReport().GetProcedure() != "/dbselect.v1.DbSelectService/GetRows" {
		t.Fatalf("crashes = %v", r.Crashes())
	}
}

func TestScrubStack(t *testing.T) {
	tests := map[string]struct {
		in, want string
	}{
		"a function's arguments":   {in: "main.run(0xc000010000, {0x4b2a3c, 0x5})", want: "main.run(...)"},
		"a method's":               {in: "github.com/MicahParks/dbselect/internal/service.(*Service).GetRows(0xc0001, {0x7f, 0xc0002}, 0xc0003)", want: "github.com/MicahParks/dbselect/internal/service.(*Service).GetRows(...)"},
		"panic's value":            {in: "panic({0x7d9280?, 0xc0000140a0?})", want: "panic(...)"},
		"none":                     {in: "main.main()", want: "main.main()"},
		"elided":                   {in: "main.run(...)", want: "main.run(...)"},
		"a file line stays":        {in: "\t/project/cmd/dbselect/main.go:42 +0x1d", want: "\t/project/cmd/dbselect/main.go:42 +0x1d"},
		"a goroutine line stays":   {in: "goroutine 7 [running]:", want: "goroutine 7 [running]:"},
		"created by stays":         {in: "created by main.main in goroutine 1", want: "created by main.main in goroutine 1"},
		"a generic function's":     {in: "slices.SortFunc[...](...)", want: "slices.SortFunc[...](...)"},
		"a closure's":              {in: "main.main.func1(0x1)", want: "main.main.func1(...)"},
		"a register line stays":    {in: "rax    0x0", want: "rax    0x0"},
		"nested parentheses close": {in: "main.(*T).f(0x1, {0x2, 0x3})", want: "main.(*T).f(...)"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := strings.TrimSuffix(scrubStack(tt.in), "\n"); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
	t.Run("the stack keeps to 48 KiB", func(t *testing.T) {
		if got := scrubStack(strings.Repeat("main.f(0x1)\n\t/x.go:1\n", 10_000)); len(got) > maxStack || len(got) < maxStack-64 {
			t.Fatalf("%d bytes", len(got))
		}
	})
}

func TestFatalMessage(t *testing.T) {
	tests := map[string]struct {
		output, want string
	}{
		"SIGQUIT":          {output: "SIGQUIT: quit\nPC=0x47e2c1 m=0 sigcode=0\n\ngoroutine 1 [running]:\nmain.main()\n", want: "SIGQUIT: quit"},
		"a fatal error":    {output: "fatal error: concurrent map writes\n\ngoroutine 1 [running]:\n", want: "fatal error: concurrent map writes"},
		"a nil pointer":    {output: "panic: runtime error: invalid memory address or nil pointer dereference\n[signal SIGSEGV: segmentation violation code=0x1 addr=0x0 pc=0x4]\n\ngoroutine 1 [running]:\n", want: "panic: runtime error: invalid memory address or nil pointer dereference"},
		"a repanic":        {output: "panic: " + secret + " [recovered]\n\tpanic: runtime error: index out of range [1] with length 0\n\ngoroutine 1 [running]:\n", want: "panic: runtime error: index out of range [1] with length 0"},
		"a value withheld": {output: "panic: " + secret + "\n\ngoroutine 1 [running]:\n", want: "panic: withheld"},
		"a nil map":        {output: "panic: assignment to entry in nil map\n\ngoroutine 1 [running]:\n", want: "panic: assignment to entry in nil map"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			message, stack := fatal(tt.output)
			if message != tt.want || !strings.HasPrefix(stack, "goroutine 1 [running]:") {
				t.Fatalf("message %q, stack %q", message, stack)
			}
		})
	}
}

// A panic that a goroutine beside the request passed on is reported as it was there.
func TestRecoverPassedOn(t *testing.T) {
	r, _ := folder(t, answered)
	handler := r.Recover(func(ctx context.Context, _ connect.Spec, _ connect.ServerStream) error {
		g, _ := crash.WithContext(ctx)
		g.Go(func() error {
			bump(nil)
			return nil
		})
		return g.Wait()
	})
	if err := handler(t.Context(), connect.Spec{Procedure: "/x"}, nil); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("err = %v", err)
	}
	kept := r.Crashes()[0].GetReport()
	if kept.GetMessage() != "panic: assignment to entry in nil map" || !strings.Contains(kept.GetStack(), "report.bump") {
		t.Errorf("kept %q at\n%s", kept.GetMessage(), kept.GetStack())
	}
}
