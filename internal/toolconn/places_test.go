package toolconn

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/config"
)

// sealed is plain as DBeaver writes a credentials file under key.
func sealed(t *testing.T, plain string, key []byte) []byte {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	text := append([]byte(plain), bytes.Repeat([]byte{byte(pad)}, pad)...)
	vector := []byte("0123456789abcdef")
	cipher.NewCBCEncrypter(block, vector).CryptBlocks(text, text)
	return append(vector, text...)
}

const credentials = `{
	"pg-1":{"#connection":{"user":"reader","password":"hunter2-pg"},"network/ssh_tunnel":{"user":"ops2","password":"hunter2-ssh"}},
	"my-1":{"#connection":{"user":"reader"}},
	"profile:office":{"network/ssh_tunnel/profile/office":{"user":"desk","password":"hunter2-desk"}}
}`

// machine is a home with every tool's files in it, for one system.
func machine(t *testing.T, system string) Places {
	t.Helper()
	home := t.TempDir()
	p := Places{Home: home, OS: system, Env: func(string) string { return "" }}
	put := func(data []byte, path ...string) {
		at := filepath.Join(append([]string{home}, path...)...)
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	settings, workspace, tablePlus := filepath.Join(".config"), filepath.Join(".local", "share", "DBeaverData"), ""
	switch system {
	case "darwin":
		settings = filepath.Join("Library", "Application Support")
		workspace = filepath.Join("Library", "DBeaverData")
		tablePlus = filepath.Join("Library", "Application Support", "com.tinyapp.TablePlus", "Data")
	case "windows":
		settings = filepath.Join("AppData", "Roaming")
		workspace = filepath.Join("AppData", "Roaming", "DBeaverData")
		tablePlus = filepath.Join("AppData", "Local", "com.tinyapp.TablePlus", "Data")
	}
	put(fixture(t, "azuredatastudio", "settings.json"), settings, "azuredatastudio", "User", "settings.json")
	for _, version := range []string{"DataGrip2024.3", "DataGrip2025.1"} {
		project := filepath.Join(settings, "JetBrains", version, "projects", "default", ".idea")
		put(fixture(t, "datagrip", "dataSources.xml"), project, "dataSources.xml")
		put(fixture(t, "datagrip", "dataSources.local.xml"), project, "dataSources.local.xml")
	}
	put(fixture(t, "datagrip", "sshConfigs.xml"), settings, "JetBrains", "DataGrip2025.1", "options", "sshConfigs.xml")
	metadata := filepath.Join(workspace, "workspace6", "General", ".dbeaver")
	put(fixture(t, "dbeaver", "data-sources.json"), metadata, "data-sources.json")
	put(sealed(t, credentials, dbeaverKey), metadata, "credentials-config.json")
	if tablePlus != "" {
		put(fixture(t, "tableplus", "Connections.plist"), tablePlus, "Connections.plist")
		put(fixture(t, "tableplus", "ConnectionGroups.plist"), tablePlus, "ConnectionGroups.plist")
	}
	return p
}

func foundIn(t *testing.T, found []Found, tool string) Found {
	t.Helper()
	i := slices.IndexFunc(found, func(f Found) bool { return f.Tool == tool })
	if i < 0 {
		t.Fatalf("no file of %s was found", Label(tool))
	}
	if found[i].Err != nil {
		t.Fatalf("%s: %v", Label(tool), found[i].Err)
	}
	return found[i]
}

func TestLook(t *testing.T) {
	tests := map[string]struct {
		want []string
	}{
		"linux":   {want: []string{config.ImportAzureDataStudio, config.ImportDataGrip, config.ImportDBeaver}},
		"darwin":  {want: config.ImportTools},
		"windows": {want: config.ImportTools},
	}
	for system, tt := range tests {
		t.Run(system, func(t *testing.T) {
			p := machine(t, system)
			found := p.Look(false)
			var tools []string
			for _, f := range found {
				tools = append(tools, f.Tool)
			}
			if !slices.Equal(tools, tt.want) {
				t.Fatalf("found files of %v, want %v", tools, tt.want)
			}
			grip := foundIn(t, found, config.ImportDataGrip)
			if !strings.Contains(grip.Path, "DataGrip2025.1") {
				t.Errorf("read %s, want the newest version's", grip.Path)
			}
			if c := named(t, grip.Result, "app"); c.Entry.SSH == nil || c.Entry.SSH.Host != "bastion.example.com" {
				t.Errorf("DataGrip's SSH tunnel was not read: %s", line(c))
			}
			if short := p.Short(grip.Path); !strings.HasPrefix(short, "~") {
				t.Errorf("the path is shown as %s", short)
			}
		})
	}
}

func TestLookNowhere(t *testing.T) {
	p := Places{Home: t.TempDir(), OS: "linux", Env: func(string) string { return "" }}
	if found := p.Look(true); len(found) != 0 {
		t.Errorf("found %d files in an empty home", len(found))
	}
	if usual := p.Usual(config.ImportDBeaver); len(usual) == 0 {
		t.Error("nowhere is named as DBeaver's place")
	}
}

// lock makes a file unreadable, where the system and the user allow it.
func lock(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("every file is readable here")
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
}

func dbeaverFile(p Places, name string) string {
	return filepath.Join(p.Home, ".local", "share", "DBeaverData", "workspace6", "General", ".dbeaver", name)
}

// TestCredentials reads DBeaver's credentials file where it is asked to, and nowhere else.
func TestCredentials(t *testing.T) {
	write := func(name string, data []byte) func(*testing.T, Places) {
		return func(t *testing.T, p Places) {
			if err := os.WriteFile(dbeaverFile(p, name), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	tests := map[string]struct {
		change    func(*testing.T, Places)
		passwords bool
		want      string
		wantNote  string
	}{
		"off":                    {want: ""},
		"on":                     {passwords: true, want: "hunter2-pg"},
		"off, a master password": {change: write("project-settings.json", []byte(`{"useProjectPassword":true}`))},
		"on, a master password": {
			change:    write("project-settings.json", []byte(`{"useProjectPassword":true}`)),
			passwords: true, wantNote: dbeaverMaster,
		},
		"on, another key": {
			change:    write("credentials-config.json", sealed(t, credentials, []byte("another key 1234"))),
			passwords: true, wantNote: dbeaverSealed,
		},
		"on, cut short": {change: write("credentials-config.json", []byte("abc")), passwords: true, wantNote: dbeaverSealed},
		"on, unreadable": {
			change: func(t *testing.T, p Places) {
				lock(t, dbeaverFile(p, "credentials-config.json"))
			},
			passwords: true, wantNote: dbeaverSealed,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p := machine(t, "linux")
			if tt.change != nil {
				tt.change(t, p)
			}
			found := foundIn(t, p.Look(tt.passwords), config.ImportDBeaver)
			c := named(t, found.Result, "app")
			if c.Entry.Password != tt.want {
				t.Error("the password is not the one expected")
			}
			if found.PasswordNote != tt.wantNote {
				t.Errorf("note %q, want %q", found.PasswordNote, tt.wantNote)
			}
			if tt.want == "" {
				return
			}
			if c.Entry.Username != "reader" || c.Entry.SSH.User != "ops2" || c.Entry.SSH.KeyFile.Passphrase != "hunter2-ssh" {
				t.Errorf("the credentials were not taken: %s", line(c))
			}
			if s := named(t, found.Result, "by-profile").Entry.SSH; s.User != "desk" || s.Password.Password != "hunter2-desk" {
				t.Error("the network profile's own credentials were not taken")
			}
			if text := fmt.Sprintf("%+v %+v", c.Bare(), c.Bare().SSH.KeyFile); strings.Contains(text, "hunter2") {
				t.Error("Bare keeps a secret")
			}
		})
	}
}

// TestCredentialsNotOpened makes the credentials file unreadable: with passwords off the same connections are read, and
// nothing is said of the file.
func TestCredentialsNotOpened(t *testing.T) {
	p := machine(t, "linux")
	path := dbeaverFile(p, "credentials-config.json")
	files, err := p.read(config.ImportDBeaver, dbeaverFile(p, "data-sources.json"), false)
	if err != nil {
		t.Fatal(err)
	}
	if files.Credentials != nil {
		t.Error("the credentials file was read with passwords off")
	}
	before := foundIn(t, p.Look(false), config.ImportDBeaver)
	lock(t, path)
	after := foundIn(t, p.Look(false), config.ImportDBeaver)
	if len(after.Connections) == 0 || len(after.Connections) != len(before.Connections) || after.PasswordNote != "" {
		t.Errorf("%d connections with the file unreadable, %d before, note %q", len(after.Connections), len(before.Connections), after.PasswordNote)
	}
	for i, c := range after.Connections {
		if c.ID != before.Connections[i].ID {
			t.Errorf("%s has another ID on a second look", c.Entry.Name)
		}
	}
}

func TestLocked(t *testing.T) {
	p := machine(t, "linux")
	if err := os.WriteFile(dbeaverFile(p, "project-settings.json"), []byte(`{"secureProject":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	found := p.Look(true)
	i := slices.IndexFunc(found, func(f Found) bool { return f.Tool == config.ImportDBeaver })
	if i < 0 || found[i].Err == nil || len(found[i].Connections) > 0 {
		t.Error("a project under a master password was read")
	}
}
