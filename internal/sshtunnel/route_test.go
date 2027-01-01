package sshtunnel

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// hopOf is the part of a resolved hop a route test checks.
type hopOf struct {
	addr    string
	user    string
	command []string
}

func TestResolveRoutes(t *testing.T) {
	t.Setenv("USER", "local")
	tests := map[string]struct {
		config string
		params Params
		want   []hopOf
	}{
		"no jump": {
			config: "Host db\n\tHostName 10.0.0.9\n",
			params: Params{Host: "db"},
			want:   []hopOf{{addr: "10.0.0.9:22", user: "local"}},
		},
		"ProxyJump through two": {
			config: "Host db\n\tHostName 10.0.0.9\n\tProxyJump ops@edge:2222,bastion\nHost bastion\n\tHostName 10.0.0.5\n\tUser deploy\n",
			params: Params{Host: "db", User: "app"},
			want: []hopOf{
				{addr: "edge:2222", user: "ops"},
				{addr: "10.0.0.5:22", user: "deploy"},
				{addr: "10.0.0.9:22", user: "app"},
			},
		},
		"ProxyJump as a URL": {
			config: "Host db\n\tProxyJump ssh://ops@edge:2222\n",
			params: Params{Host: "db"},
			want:   []hopOf{{addr: "edge:2222", user: "ops"}, {addr: "db:22", user: "local"}},
		},
		"the form's jump hosts override ProxyJump": {
			config: "Host db\n\tProxyJump edge\n",
			params: Params{Host: "db", Jump: []string{"other"}},
			want:   []hopOf{{addr: "other:22", user: "local"}, {addr: "db:22", user: "local"}},
		},
		"the form's jump hosts override ProxyCommand": {
			config: "Host db\n\tProxyCommand nc %h %p\n",
			params: Params{Host: "db", Jump: []string{"other"}},
			want:   []hopOf{{addr: "other:22", user: "local"}, {addr: "db:22", user: "local"}},
		},
		"the first jump host's own ProxyJump is followed": {
			config: "Host bastion\n\tProxyJump edge\n",
			params: Params{Host: "db", Jump: []string{"bastion", "inner"}},
			want: []hopOf{
				{addr: "edge:22", user: "local"},
				{addr: "bastion:22", user: "local"},
				{addr: "inner:22", user: "local"},
				{addr: "db:22", user: "local"},
			},
		},
		"a later jump host's own ProxyJump is not": {
			config: "Host inner\n\tProxyJump edge\n",
			params: Params{Host: "db", Jump: []string{"bastion", "inner"}},
			want: []hopOf{
				{addr: "bastion:22", user: "local"},
				{addr: "inner:22", user: "local"},
				{addr: "db:22", user: "local"},
			},
		},
		"ProxyJump none": {
			config: "Host db\n\tProxyJump none\n",
			params: Params{Host: "db"},
			want:   []hopOf{{addr: "db:22", user: "local"}},
		},
		"ProxyCommand with its tokens": {
			config: "Host db\n\tHostName 10.0.0.9\n\tPort 2200\n\tProxyCommand exec 'cloudflared' access ssh --hostname %h:%p --user %r --alias %n --pct %%\n",
			params: Params{Host: "db", User: "app"},
			want: []hopOf{{addr: "10.0.0.9:2200", user: "app", command: []string{
				"cloudflared", "access", "ssh", "--hostname", "10.0.0.9:2200", "--user", "app", "--alias", "db", "--pct", "%",
			}}},
		},
		"a jump host's ProxyCommand starts the route": {
			config: "Host bastion\n\tProxyCommand nc %h %p\n",
			params: Params{Host: "db", Jump: []string{"bastion"}},
			want: []hopOf{
				{addr: "bastion:22", user: "local", command: []string{"nc", "bastion", "22"}},
				{addr: "db:22", user: "local"},
			},
		},
		"an IPv6 jump host": {
			params: Params{Host: "db", Jump: []string{"ops@[fd00::5]:2222", "[fd00::6]"}},
			want: []hopOf{
				{addr: "[fd00::5]:2222", user: "ops"},
				{addr: "[fd00::6]:22", user: "local"},
				{addr: "db:22", user: "local"},
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			route, err := resolveWith(tc.params, writeSSHConfig(t, tc.config))
			if err != nil {
				t.Fatalf("Failed to resolve: %v", err)
			}
			var got []hopOf
			for _, hop := range route {
				got = append(got, hopOf{addr: hop.Addr, user: hop.User, command: hop.ProxyCommand})
			}
			if !slices.EqualFunc(got, tc.want, func(a, b hopOf) bool {
				return a.addr == b.addr && a.user == b.user && slices.Equal(a.command, b.command)
			}) {
				t.Errorf("Route = %+v, want %+v.", got, tc.want)
			}
		})
	}
}

func TestResolveRefuses(t *testing.T) {
	tests := map[string]struct {
		config string
		params Params
		want   string
		is     error
	}{
		"a ProxyJump loop": {
			config: "Host a\n\tProxyJump b\nHost b\n\tProxyJump a\n",
			params: Params{Host: "a", User: "u"},
			want:   "more than 8",
		},
		"a ProxyJump for every host": {
			config: "Host *\n\tProxyJump edge\n",
			params: Params{Host: "anything", User: "u"},
			want:   "more than 8",
		},
		"a key file and a password": {
			params: Params{Host: "db", User: "u", Key: &Key{Path: "/keys/db"}, Password: &Password{Secret: "hunter2"}},
			want:   "not both",
		},
		"too many jump hosts": {
			params: Params{Host: "db", User: "u", Jump: []string{"1", "2", "3", "4", "5", "6", "7", "8"}},
			want:   "more than 8",
		},
		"a ProxyCommand with a pipe": {
			config: "Host db\n\tProxyCommand nc %h %p | tee log\n",
			params: Params{Host: "db", User: "u"},
			want:   "sh -c",
			is:     ErrProxyCommand,
		},
		"a ProxyCommand with a variable": {
			config: "Host db\n\tProxyCommand nc $HOST %p\n",
			params: Params{Host: "db", User: "u"},
			is:     ErrProxyCommand,
		},
		"a ProxyCommand with an unknown token": {
			config: "Host db\n\tProxyCommand nc %h %C\n",
			params: Params{Host: "db", User: "u"},
			want:   "%C",
			is:     ErrProxyCommand,
		},
		"a jump host with a bad port": {
			params: Params{Host: "db", User: "u", Jump: []string{"edge:ssh"}},
			want:   "port",
		},
		"a key file with no path": {
			params: Params{Host: "db", User: "u", Key: &Key{}},
			want:   "path",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := resolveWith(tc.params, writeSSHConfig(t, tc.config))
			if err == nil {
				t.Fatal("Resolved a route that should be refused.")
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Error = %q, want it to say %q.", err, tc.want)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("Error = %v, want %v.", err, tc.is)
			}
		})
	}
}

func TestResolveSignIn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USER", "local")
	t.Setenv("SSH_AUTH_SOCK", "/run/agent.sock")
	key := &Key{Path: "/keys/prod", Passphrase: "secret"}
	password := &Password{Secret: "hunter2"}
	tests := map[string]struct {
		config   string
		params   Params
		agent    string
		files    [][]string
		key      *Key
		password *Password
	}{
		"the agent, then ssh's default files": {
			params: Params{Host: "db"},
			agent:  "/run/agent.sock",
			files: [][]string{{
				filepath.Join(home, ".ssh", "id_rsa"),
				filepath.Join(home, ".ssh", "id_ecdsa"),
				filepath.Join(home, ".ssh", "id_ed25519"),
			}},
		},
		"each hop's own IdentityFile": {
			config: "Host bastion\n\tIdentityFile ~/.ssh/bastion\n\tIdentityFile %d/.ssh/%r@%h\nHost db\n\tIdentityFile /keys/db\n\tIdentityAgent /run/other.sock\n",
			params: Params{Host: "db", Jump: []string{"ops@bastion"}},
			agent:  "/run/other.sock",
			files: [][]string{
				{filepath.Join(home, ".ssh", "bastion"), filepath.Join(home, ".ssh", "ops@bastion")},
				{"/keys/db"},
			},
		},
		"IdentityAgent none leaves the files": {
			config: "Host db\n\tIdentityAgent none\n\tIdentityFile /keys/db\n",
			params: Params{Host: "db"},
			files:  [][]string{{"/keys/db"}},
		},
		"a key file signs in every hop alone": {
			config: "Host db\n\tIdentityFile /keys/db\n",
			params: Params{Host: "db", Jump: []string{"bastion"}, Key: key},
			files:  [][]string{nil, nil},
			key:    key,
		},
		"a password signs in every hop alone": {
			config:   "Host db\n\tIdentityFile /keys/db\n",
			params:   Params{Host: "db", Jump: []string{"bastion"}, Password: password},
			files:    [][]string{nil, nil},
			password: password,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			route, err := resolveWith(tc.params, writeSSHConfig(t, tc.config))
			if err != nil {
				t.Fatalf("Failed to resolve: %v", err)
			}
			if len(route) != len(tc.files) {
				t.Fatalf("Route has %d hops, want %d.", len(route), len(tc.files))
			}
			for i, hop := range route {
				if hop.AgentSocket != tc.agent {
					t.Errorf("Hop %d's agent = %q, want %q.", i, hop.AgentSocket, tc.agent)
				}
				if !slices.Equal(hop.IdentityFiles, tc.files[i]) {
					t.Errorf("Hop %d's identity files = %q, want %q.", i, hop.IdentityFiles, tc.files[i])
				}
				if hop.Key != tc.key {
					t.Errorf("Hop %d's key = %v, want %v.", i, hop.Key, tc.key)
				}
				if hop.Password != tc.password {
					t.Errorf("Hop %d's password = %v, want %v.", i, hop.Password, tc.password)
				}
			}
		})
	}
}

func TestParseHop(t *testing.T) {
	tests := map[string]struct {
		spec string
		want hop
	}{
		"a host":             {spec: "edge", want: hop{alias: "edge"}},
		"a user and a port":  {spec: "ops@edge:2222", want: hop{alias: "edge", user: "ops", port: 2222}},
		"spaces around":      {spec: " edge ", want: hop{alias: "edge"}},
		"a URL":              {spec: "ssh://ops@edge:2222", want: hop{alias: "edge", user: "ops", port: 2222}},
		"an IPv6 address":    {spec: "[fd00::5]:22", want: hop{alias: "fd00::5", port: 22}},
		"a bare IPv6":        {spec: "fd00::5", want: hop{alias: "fd00::5"}},
		"an @ in the user":   {spec: "me@corp@edge", want: hop{alias: "edge", user: "me@corp"}},
		"a bracketed IPv6":   {spec: "[fd00::5]", want: hop{alias: "fd00::5"}},
		"an alias with dots": {spec: "edge.example.com:22", want: hop{alias: "edge.example.com", port: 22}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := parseHop(tc.spec)
			if err != nil {
				t.Fatalf("Failed to parse %q: %v", tc.spec, err)
			}
			if got != tc.want {
				t.Errorf("parseHop(%q) = %+v, want %+v.", tc.spec, got, tc.want)
			}
		})
	}
}

func TestSplitWords(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	tests := map[string]struct {
		line    string
		want    []string
		refused bool
	}{
		"blanks":               {line: " nc\t%h  %p ", want: []string{"nc", "%h", "%p"}},
		"single quotes":        {line: `aws --parameters 'portNumber=%p' x`, want: []string{"aws", "--parameters", "portNumber=%p", "x"}},
		"double quotes":        {line: `a "b c" "d\"e" "f\\g" "h\i"`, want: []string{"a", "b c", `d"e`, `f\g`, `h\i`}},
		"touching parts":       {line: `a'b c'"d"`, want: []string{"ab cd"}},
		"an empty word":        {line: `a "" b`, want: []string{"a", "", "b"}},
		"a backslash":          {line: `a\ b \|`, want: []string{"a b", "|"}},
		"a leading tilde":      {line: "~/bin/proxy a~b", want: []string{"/home/me/bin/proxy", "a~b"}},
		"a quoted pipe":        {line: `sh -c 'nc %h %p | cat'`, want: []string{"sh", "-c", "nc %h %p | cat"}},
		"a pipe":               {line: "nc %h %p | cat", refused: true},
		"a list":               {line: "a; b", refused: true},
		"a background":         {line: "a &", refused: true},
		"a redirect":           {line: "a > log", refused: true},
		"a substitution":       {line: "a `b`", refused: true},
		"a variable":           {line: "a $B", refused: true},
		"a quoted variable":    {line: `a "$B"`, refused: true},
		"an open quote":        {line: `a 'b`, refused: true},
		"a lone backslash":     {line: `a \`, refused: true},
		"a subshell":           {line: "(a)", refused: true},
		"a single-quoted $":    {line: `a '$B'`, want: []string{"a", "$B"}},
		"an escaped $ in dqs":  {line: `a "\$B"`, want: []string{"a", "$B"}},
		"nothing":              {line: "", want: nil},
		"a tilde in the quote": {line: `'~/x'`, want: []string{"~/x"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := splitWords(tc.line)
			if tc.refused {
				if err == nil {
					t.Fatalf("splitWords(%q) = %q, want it refused.", tc.line, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("splitWords(%q): %v", tc.line, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("splitWords(%q) = %q, want %q.", tc.line, got, tc.want)
			}
		})
	}
}

// TestProxyCommandRefuses holds what fills a ProxyCommand's tokens to what OpenSSH 10.2 takes for a host and a user.
func TestProxyCommandRefuses(t *testing.T) {
	const command = "Host *\n\tProxyCommand sh -c 'nc %h %p'\n"
	const asUser = "Host *\n\tProxyCommand sh -c 'nc -u %r gate %p'\n"
	for name, tt := range map[string]struct {
		config  string
		params  Params
		refused bool
	}{
		"a host that substitutes":    {config: command, params: Params{Host: "a$(id)", User: "u"}, refused: true},
		"one that ends the command":  {config: command, params: Params{Host: "a;id", User: "u"}, refused: true},
		"one in backticks":           {config: command, params: Params{Host: "`id`", User: "u"}, refused: true},
		"one of two words":           {config: command, params: Params{Host: "a b", User: "u"}, refused: true},
		"a user on two lines":        {config: asUser, params: Params{Host: "db", User: "a\nid"}, refused: true},
		"one that is an option":      {config: command, params: Params{Host: "-oProxyCommand=id", User: "u"}, refused: true},
		"one with a quote":           {config: command, params: Params{Host: "a'b", User: "u"}, refused: true},
		"one with a brace":           {config: command, params: Params{Host: "a{b", User: "u"}, refused: true},
		"one with a control":         {config: command, params: Params{Host: "a\x01b", User: "u"}, refused: true},
		"an alias":                   {config: "Host *\n\tHostName gate\n\tProxyCommand sh -c 'nc %n %p'\n", params: Params{Host: "a|id", User: "u"}, refused: true},
		"a jump host":                {config: command, params: Params{Host: "db", User: "u", Jump: []string{"a$(id)"}}, refused: true},
		"a jump host's user":         {config: asUser, params: Params{Host: "db", User: "u", Jump: []string{"$(id)@gate"}}, refused: true},
		"a user that substitutes":    {config: asUser, params: Params{Host: "db", User: "a$(id)"}, refused: true},
		"one that adds an option":    {config: asUser, params: Params{Host: "db", User: "a -e id"}, refused: true},
		"a user that is an option":   {config: asUser, params: Params{Host: "db", User: "-e"}, refused: true},
		"a user with a backslash":    {config: asUser, params: Params{Host: "db", User: "a\\"}, refused: true},
		"a name":                     {config: command, params: Params{Host: "db-1.example.com", User: "u"}},
		"an address":                 {config: command, params: Params{Host: "fe80::1%eth0", User: "u"}},
		"a name of another alphabet": {config: command, params: Params{Host: "bücher.example", User: "u"}},
		"a user with an @":           {config: asUser, params: Params{Host: "db", User: "jane.doe@example.com"}},
		"a user of two words":        {config: asUser, params: Params{Host: "db", User: "jane doe"}},
		"a user the command ignores": {config: command, params: Params{Host: "db", User: `CORP\jane`}},
		"a key file's name":          {config: "Host *\n\tIdentityFile /keys/%r\n", params: Params{Host: "db", User: `CORP\jane`}},
		"no command":                 {params: Params{Host: "a$(id)", User: "u"}},
	} {
		t.Run(name, func(t *testing.T) {
			route, err := resolveWith(tt.params, writeSSHConfig(t, tt.config))
			if !tt.refused && err != nil || tt.refused && !errors.Is(err, ErrProxyCommand) {
				t.Errorf("route = %+v, err = %v, want refused = %v", route, err, tt.refused)
			}
		})
	}
}

func TestExpandTokens(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	t.Setenv("USER", "local")
	tk := tokens{host: "10.0.0.9", port: 2200, user: "app", alias: "db"}
	tests := map[string]struct {
		value   string
		want    string
		refused bool
	}{
		"every token": {value: "%h %p %r %n %d %u %%", want: "10.0.0.9 2200 app db /home/me local %"},
		"none":        {value: "plain", want: "plain"},
		"touching":    {value: "%r@%h:%p", want: "app@10.0.0.9:2200"},
		"unknown":     {value: "%C", refused: true},
		"a lone %":    {value: "a%", refused: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := tk.expand(tc.value)
			if tc.refused {
				if err == nil {
					t.Fatalf("expand(%q) = %q, want it refused.", tc.value, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("expand(%q): %v", tc.value, err)
			}
			if got != tc.want {
				t.Errorf("expand(%q) = %q, want %q.", tc.value, got, tc.want)
			}
		})
	}
}
