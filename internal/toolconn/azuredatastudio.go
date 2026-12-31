package toolconn

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

var errSettings = errors.New("the file is not the settings.json Azure Data Studio writes")

// adsProviders are the providers of Azure Data Studio, its own and its extensions', that dbSelect connects to.
var adsProviders = map[string]string{"mssql": "sqlserver", "pgsql": "postgresql", "mysql": "mysql"}

func readAzureDataStudio(f Files) (Result, error) {
	var settings struct {
		Connections []struct {
			Options  map[string]any `json:"options"`
			Group    string         `json:"groupId"`
			Provider string         `json:"providerName"`
		} `json:"datasource.connections"`
		Groups []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Parent string `json:"parentId"`
		} `json:"datasource.connectionGroups"`
	}
	if json.Unmarshal(plainJSON(f.Main), &settings) != nil {
		return Result{}, errSettings
	}
	names, parents := map[string]string{}, map[string]string{}
	for _, g := range settings.Groups {
		// Every group hangs from one called ROOT, which the tool does not show.
		if g.Name != "ROOT" {
			names[g.ID], parents[g.ID] = g.Name, g.Parent
		}
	}
	var out Result
	for _, saved := range settings.Connections {
		var c Connection
		o := options{}
		for name, value := range saved.Options {
			o.set(name, scalar(value))
		}
		slices.SortFunc(o, func(a, b option) int { return strings.Compare(a.name, b.name) })
		c.Folder = folderPath(saved.Group, names, parents)
		c.Entry.Name = o.first("connectionName")
		at, port := o.first("server", "host"), o.first("port")
		database := o.first("database", "dbname")
		if c.Entry.Name == "" {
			c.Entry.Name = strings.Trim(at+" "+database, " ")
		}
		c.Entry.Engine = adsProviders[strings.ToLower(saved.Provider)]
		how := strings.ToLower(o.first("authenticationType"))
		c.login(&o, f.Passwords)
		c.Entry.Database = text(database)
		switch c.Entry.Engine {
		case "sqlserver":
			c.sqlserver(at, port)
			// Azure Data Studio encrypts and verifies unless told not to.
			o.unless("encrypt", "true")
			c.encrypt(c.encrypted(&o))
		case "postgresql":
			c.address(at, port)
			// libpq verifies a certificate under require where it is given an authority to verify it by.
			if authority := scalar(saved.Options["sslrootcert"]); authority != "" && strings.EqualFold(scalar(saved.Options["sslmode"]), "require") {
				o.set("sslmode", "verify-ca")
			}
			c.encrypt(c.encrypted(&o))
		case "mysql":
			c.address(at, port)
			// The extension's own ssl option, require where it is not set.
			o.unless("ssl", "require")
			o.set("sslMode", o.first("ssl"))
			c.encrypt(c.encrypted(&o))
		default:
			c.unsupported(saved.Provider)
		}
		switch how {
		case "", "sqllogin":
		case "integrated":
			c.windows()
		default:
			c.entra()
		}
		c.leaveOut(o)
		out.Connections = append(out.Connections, c)
	}
	return out, nil
}

// scalar is a JSON value's text, empty for a list or an object.
func scalar(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	case nil, []any, map[string]any:
		return ""
	}
	return fmt.Sprint(value)
}

// folderPath is a group's name after its parents', by their ids.
func folderPath(id string, names, parents map[string]string) string {
	var path []string
	for seen := 0; id != "" && names[id] != "" && seen < maxDepth; seen++ {
		path = append([]string{name(names[id])}, path...)
		id = parents[id]
	}
	return strings.Join(path, "/")
}

// plainJSON is JSON with comments and trailing commas, as VS Code's settings are, without either.
func plainJSON(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); i++ {
		switch b := data[i]; {
		case b == '"':
			from := i
			for i++; i < len(data) && data[i] != '"'; i++ {
				if data[i] == '\\' {
					i++
				}
			}
			out = append(out, data[from:min(i+1, len(data))]...)
		case b == '/' && i+1 < len(data) && data[i+1] == '/':
			for i < len(data) && data[i] != '\n' {
				i++
			}
		case b == '/' && i+1 < len(data) && data[i+1] == '*':
			end := bytes.Index(data[i+2:], []byte("*/"))
			if end < 0 {
				return out
			}
			i += end + 3
		case b == '}' || b == ']':
			if trimmed := bytes.TrimRight(out, " \t\r\n"); bytes.HasSuffix(trimmed, []byte(",")) {
				out = trimmed[:len(trimmed)-1]
			}
			out = append(out, b)
		default:
			out = append(out, b)
		}
	}
	return out
}
