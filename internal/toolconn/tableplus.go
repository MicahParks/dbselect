package toolconn

import (
	"errors"
	"strings"

	"github.com/MicahParks/dbselect/internal/config"
)

var (
	errTablePlus       = errors.New("the file is not the Connections.plist TablePlus writes")
	errTablePlusGroups = errors.New("this is TablePlus's file of groups: choose the Connections.plist beside it")
)

// tablePlusDrivers are TablePlus's drivers whose databases dbSelect connects to.
var tablePlusDrivers = map[string]string{
	"postgresql": "postgresql", "mysql": "mysql", "mariadb": "mariadb", "microsoftsqlserver": "sqlserver", "sqlite": "sqlite",
	"redis": "redis", "cockroachdb": "cockroachdb", "cockroach": "cockroachdb", "clickhouse": "clickhouse", "oracle": "oracle",
	"mongodb": "mongodb", "mongo": "mongodb",
}

// tablePlusTLS is what each place in a driver's TLS menu means. TablePlus documents none of them, and its versions
// differ on MySQL's fourth, which is read as the strictest.
var tablePlusTLS = map[string][]tls{
	"postgresql":  {tlsPrefer, tlsOff, tlsRequire, tlsPrefer, tlsVerifyCA, tlsVerify},
	"cockroachdb": {tlsPrefer, tlsOff, tlsRequire, tlsPrefer, tlsVerifyCA, tlsVerify},
	"mysql":       {tlsPrefer, tlsOff, tlsRequire, tlsVerify, tlsVerify, tlsVerify},
	"mariadb":     {tlsPrefer, tlsRequire, tlsVerify},
	"redis":       {tlsOff, tlsRequire},
}

func readTablePlus(f Files) (Result, error) {
	root, err := parsePlist(f.Main)
	saved, ok := root.([]any)
	if err != nil || !ok {
		return Result{}, errTablePlus
	}
	names, parents := map[string]string{}, map[string]string{}
	if groups, err := parsePlist(f.Groups); err == nil {
		list, _ := groups.([]any)
		for _, at := range list {
			g, _ := at.(map[string]any)
			id := object(g).text("ID")
			names[id], parents[id] = object(g).text("Name"), object(g).text("GroupID")
		}
	}
	var out Result
	for _, at := range saved {
		entry, _ := at.(map[string]any)
		c := object(entry)
		if c["Driver"] == nil {
			if c["Name"] != nil && c["ConnectionName"] == nil {
				return Result{}, errTablePlusGroups
			}
			return Result{}, errTablePlus
		}
		out.Connections = append(out.Connections, tablePlusConnection(c, folderPath(c.text("GroupID"), names, parents)))
	}
	return out, nil
}

func tablePlusConnection(saved object, folder string) Connection {
	c := Connection{Folder: folder}
	c.Entry.Name = saved.text("ConnectionName")
	driver := saved.text("Driver")
	c.Entry.Engine = tablePlusDrivers[strings.ToLower(driver)]
	if c.Entry.Engine == "" {
		c.unsupported(driver)
		return c
	}
	if color := strings.ToLower(saved.text("statusColor")); config.ValidColor(color) {
		c.Entry.Color = color
	}
	c.Entry.ConfirmWrites = strings.EqualFold(saved.text("Enviroment"), "production")
	switch {
	case truth(saved.text("isUseSocket")) || truth(saved.text("UseSock")):
		c.blocked("It reaches its server by a Unix socket, which dbSelect does not.")
		return c
	case c.Entry.Engine == "sqlite":
		path := saved.text("DatabasePath")
		if path == "" {
			path = saved.text("DatabaseHost")
		}
		c.file(path)
		if truth(saved.text("isOverSSH")) {
			c.blocked("Its file is on another machine, over SSH. dbSelect opens a file on this one.")
		}
		return c
	case c.Entry.Engine == "sqlserver":
		c.sqlserver(saved.text("DatabaseHost"), saved.text("DatabasePort"))
	case c.Entry.Engine == "redis" && saved.text("DriverVersion") == "1":
		c.blocked("It finds its server through Redis Sentinel, which dbSelect does not.")
	case strings.Contains(saved.text("DatabaseHost"), "://"):
		c.blocked("Its host is a whole URL. Add it by hand, by its URL.")
	default:
		c.address(saved.text("DatabaseHost"), saved.text("DatabasePort"))
	}
	c.Entry.Database = text(saved.text("DatabaseName"))
	c.Entry.Username = text(saved.text("DatabaseUser"))
	if c.Entry.Engine == "clickhouse" {
		c.Entry.Protocol = "http"
	}
	mode := saved.text("tLSMode")
	at, isIndex := portOf(mode)
	menu := tablePlusTLS[c.Entry.Engine]
	switch {
	case isIndex && int(at) < len(menu):
		c.encrypt(menu[at])
		if c.Entry.Engine == "mysql" && at == 3 {
			c.note("TablePlus's TLS mode for it is not one dbSelect is sure of, so dbSelect verifies the server. Edit its TLS mode if it does not connect.")
		}
	case mode != "" && mode != "0":
		c.encrypt(tlsVerify)
		c.note("TablePlus's TLS mode for it is not one dbSelect knows, so dbSelect verifies the server. Edit its TLS mode if it does not connect.")
	case menu == nil:
		c.note("TablePlus's file does not say how it encrypts. Look at its TLS mode before you connect.")
	}
	if paths, _ := saved["TlsKeyPaths"].([]any); len(paths) > 0 {
		for _, path := range paths {
			if scalar(path) != "" {
				c.LeftOut = append(c.LeftOut, "TlsKeyPaths")
			}
		}
	}
	if truth(saved.text("isOverSSH")) {
		t := tunnel{host: saved.text("ServerAddress"), port: saved.text("ServerPort"), user: saved.text("ServerUser")}
		if truth(saved.text("isUsePrivateKey")) {
			key := saved.text("ServerPrivateKeyName")
			if strings.HasPrefix(key, "/") || strings.HasPrefix(key, "~/") || strings.Contains(key, `:\`) {
				t.key = key
			} else {
				c.LeftOut = append(c.LeftOut, "ServerPrivateKeyName")
				c.note("TablePlus names its SSH key without a folder. Name the key's whole path in dbSelect, unless your SSH agent holds it.")
			}
		} else {
			t.byPassword = true
		}
		c.through(t)
	}
	return c
}
