package secret

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
)

func sh(script string) []string {
	return []string{"sh", "-c", script}
}

func TestCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands are a POSIX shell's")
	}
	tests := map[string]struct {
		argv    []string
		want    string
		wantErr string
		wantIs  error
	}{
		"the line it prints": {
			argv: []string{"printf", `%s\n`, "hunter2"},
			want: "hunter2",
		},
		"a line that is not ended": {
			argv: []string{"printf", "hunter2"},
			want: "hunter2",
		},
		"the first line of several": {
			argv: sh(`printf 'hunter2\nuser: admin\nurl: db.example.com\n'`),
			want: "hunter2",
		},
		"a line ended as Windows ends one": {
			argv: sh(`printf 'hunter2\r\nmore\r\n'`),
			want: "hunter2",
		},
		"spaces are the password's": {
			argv: []string{"printf", `%s\n`, " two words "},
			want: " two words ",
		},
		"arguments are passed as they are, with no shell": {
			argv: []string{"printf", `%s\n`, "$HOME ~ | ; * 'q'"},
			want: "$HOME ~ | ; * 'q'",
		},
		"standard input is empty": {
			argv: sh(`cat; echo read`),
			want: "read",
		},
		"what it wrote to standard error, when it fails": {
			argv:    sh(`echo secret; echo '[ERROR] "db" is not an item in the "Prod" vault' >&2; exit 1`),
			wantErr: `[ERROR] "db" is not an item in the "Prod" vault`,
		},
		"a failure that says nothing": {
			argv:    sh(`exit 3`),
			wantErr: "it ended with exit status 3 and wrote nothing to standard error",
		},
		"a first line that is empty": {
			argv:    sh(`printf '\nhunter2\n'`),
			wantErr: ErrCommandSilent.Error(),
			wantIs:  ErrCommandSilent,
		},
		"nothing printed": {
			argv:    []string{"true"},
			wantErr: ErrCommandSilent.Error(),
			wantIs:  ErrCommandSilent,
		},
		"a program that is not there": {
			argv:    []string{"dbselect-test-no-such-program", "read"},
			wantErr: `the program "dbselect-test-no-such-program" was not found on the PATH dbSelect was started with: name it by its full path`,
		},
		"a path that is not a program": {
			argv:    []string{"/dev/null"},
			wantErr: `the program "/dev/null" could not be started`,
		},
		"no program": {
			argv:    []string{""},
			wantErr: "it names no program",
		},
		"more than is kept": {
			argv: sh(`printf 'hunter2\n'; head -c 200000 /dev/zero`),
			want: "hunter2",
		},
		"a daemon it leaves holding its output": {
			argv: sh(`echo hunter2; sleep 30 &`),
			want: "hunter2",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			got, err := Command(t.Context(), tt.argv)
			if took := time.Since(start); took > 10*time.Second {
				t.Errorf("took %s", took)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Command = %q, %v, want an error containing %q", got, err, tt.wantErr)
				}
				if strings.Contains(err.Error(), "secret") {
					t.Fatalf("the error carries standard output: %v", err)
				}
				if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
					t.Fatalf("err = %v, want it to be %v", err, tt.wantIs)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("Command = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestCommandEndsWithItsContext(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands are a POSIX shell's")
	}
	tests := map[string]struct {
		end    func(context.Context) (context.Context, context.CancelFunc)
		wantIs error
	}{
		"a deadline is a prompt nobody answered": {
			end: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, 200*time.Millisecond)
			},
			wantIs: ErrCommandTime,
		},
		"a caller that left": {
			end: func(ctx context.Context) (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(ctx)
				time.AfterFunc(200*time.Millisecond, cancel)
				return ctx, cancel
			},
			wantIs: context.Canceled,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := tt.end(t.Context())
			defer cancel()
			start := time.Now()
			got, err := Command(ctx, sh(`echo hunter2; sleep 30`))
			if !errors.Is(err, tt.wantIs) || got != "" {
				t.Fatalf("Command = %q, %v, want %v", got, err, tt.wantIs)
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Fatalf("the command outlived its context by %s", took)
			}
		})
	}
}
