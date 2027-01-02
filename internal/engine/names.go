package engine

import (
	"errors"
	"net/url"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// byName holds what a config file calls each engine; byScheme, what a connection URL does.
var (
	byName = map[string]dbselectv1.Engine{
		"postgresql":    dbselectv1.Engine_ENGINE_POSTGRESQL,
		"mysql":         dbselectv1.Engine_ENGINE_MYSQL,
		"mariadb":       dbselectv1.Engine_ENGINE_MARIADB,
		"sqlite":        dbselectv1.Engine_ENGINE_SQLITE,
		"sqlserver":     dbselectv1.Engine_ENGINE_SQLSERVER,
		"oracle":        dbselectv1.Engine_ENGINE_ORACLE,
		"clickhouse":    dbselectv1.Engine_ENGINE_CLICKHOUSE,
		"trino":         dbselectv1.Engine_ENGINE_TRINO,
		"firebird":      dbselectv1.Engine_ENGINE_FIREBIRD,
		"cockroachdb":   dbselectv1.Engine_ENGINE_COCKROACHDB,
		"dynamodb":      dbselectv1.Engine_ENGINE_DYNAMODB,
		"mongodb":       dbselectv1.Engine_ENGINE_MONGODB,
		"redis":         dbselectv1.Engine_ENGINE_REDIS,
		"valkey":        dbselectv1.Engine_ENGINE_VALKEY,
		"elasticsearch": dbselectv1.Engine_ENGINE_ELASTICSEARCH,
		"opensearch":    dbselectv1.Engine_ENGINE_OPENSEARCH,
		"files":         dbselectv1.Engine_ENGINE_FILES,
		"access":        dbselectv1.Engine_ENGINE_ACCESS,
		"across":        dbselectv1.Engine_ENGINE_ACROSS,
	}
	byScheme = map[string]dbselectv1.Engine{
		"postgres":      dbselectv1.Engine_ENGINE_POSTGRESQL,
		"postgresql":    dbselectv1.Engine_ENGINE_POSTGRESQL,
		"mysql":         dbselectv1.Engine_ENGINE_MYSQL,
		"mariadb":       dbselectv1.Engine_ENGINE_MARIADB,
		"sqlite":        dbselectv1.Engine_ENGINE_SQLITE,
		"sqlserver":     dbselectv1.Engine_ENGINE_SQLSERVER,
		"oracle":        dbselectv1.Engine_ENGINE_ORACLE,
		"clickhouse":    dbselectv1.Engine_ENGINE_CLICKHOUSE,
		"trino":         dbselectv1.Engine_ENGINE_TRINO,
		"firebird":      dbselectv1.Engine_ENGINE_FIREBIRD,
		"cockroachdb":   dbselectv1.Engine_ENGINE_COCKROACHDB,
		"dynamodb":      dbselectv1.Engine_ENGINE_DYNAMODB,
		"mongodb":       dbselectv1.Engine_ENGINE_MONGODB,
		"mongodb+srv":   dbselectv1.Engine_ENGINE_MONGODB,
		"redis":         dbselectv1.Engine_ENGINE_REDIS,
		"rediss":        dbselectv1.Engine_ENGINE_REDIS,
		"valkey":        dbselectv1.Engine_ENGINE_VALKEY,
		"valkeys":       dbselectv1.Engine_ENGINE_VALKEY,
		"elasticsearch": dbselectv1.Engine_ENGINE_ELASTICSEARCH,
		"opensearch":    dbselectv1.Engine_ENGINE_OPENSEARCH,
	}
	// secretParameters are the URL parameters that carry a secret, in lower case.
	secretParameters = append([]string{
		"sslclientcertificatekeypassword", "change password", "os pass", "os password", "os hash", "os passhash", "os password hash",
		"token", "token private key", "proxy password", "proxypassword",
	}, earlierSecretParameters...)
	// earlierSecretParameters are those dbSelect knew before 1.3.0.
	earlierSecretParameters = []string{"password", "sslpassword", "wallet password", "accesstoken", "oauth2clientsecret", "sslclientkey", "extra_credentials", "sessiontoken", "tlscertificatekeyfilepassword", "authmechanismproperties", "api_key"}
)

func ByName(name string) (dbselectv1.Engine, bool) {
	e, ok := byName[name]
	return e, ok
}

// Names are what a saved connection's engine may be called. A query across connections is none's.
func Names() []string {
	names := make([]string, 0, len(byName))
	for name, e := range byName {
		if e != dbselectv1.Engine_ENGINE_ACROSS {
			names = append(names, name)
		}
	}
	return names
}

// OfScheme is the engine a connection URL's scheme names, if it names one: an http:// or https:// URL, which
// Trino, Elasticsearch, and OpenSearch each take, names none.
func OfScheme(url string) (dbselectv1.Engine, bool) {
	scheme, _, found := strings.Cut(url, ":")
	e, ok := byScheme[strings.ToLower(scheme)]
	return e, found && ok
}

// OfURL names the engine a connection URL is for: the one its scheme names, else picked, the engine chosen for it,
// else PostgreSQL, whose keyword/value form has no scheme.
func OfURL(url string, picked dbselectv1.Engine) dbselectv1.Engine {
	if e, ok := OfScheme(url); ok {
		return e
	}
	if picked != dbselectv1.Engine_ENGINE_UNSPECIFIED {
		return picked
	}
	return dbselectv1.Engine_ENGINE_POSTGRESQL
}

// Name is what a config file calls the engine.
func Name(e dbselectv1.Engine) string {
	for name, named := range byName {
		if named == e {
			return name
		}
	}
	return ""
}

// ErrUnreadableURL is a connection URL whose secrets cannot be told from the rest.
var ErrUnreadableURL = errors.New("the connection URL cannot be read to take its password out")

// RedactURL is a connection URL without the passwords it carries: the user's, and the password and sslpassword
// parameters of PostgreSQL, in a URL or in keyword/value form, SQL Server's password and new password in any case,
// go-ora's wallet password, its operating system password, and its token with its key, Trino's access token, OAuth2
// client secret, client key, and extra credentials, DynamoDB's session token, MongoDB's key file's password by either
// name and mechanism properties, which may hold an AWS session token, Elasticsearch's and OpenSearch's API key, and the
// password of ClickHouse's proxy, in a URL of an engine's scheme or an http:// or https:// one.
func RedactURL(raw string) (string, error) {
	return redactURL(raw, false)
}

// RedactURLAsEarlier is a connection URL as dbSelect before 1.3.0 kept it beside a secret in the keyring: what it did
// not know to be one is still there.
func RedactURLAsEarlier(raw string) (string, error) {
	return redactURL(raw, true)
}

func redactURL(raw string, asEarlier bool) (string, error) {
	e, known := OfScheme(raw)
	scheme, _, _ := strings.Cut(raw, ":")
	// An http:// or https:// URL is Trino's, Elasticsearch's, or OpenSearch's own, whatever engine its entry names.
	web := strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https")
	switch {
	case !known && !web:
		return redactKeywordValue(raw)
	case e == dbselectv1.Engine_ENGINE_SQLITE:
		return raw, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", ErrUnreadableURL
	}
	if _, has := u.User.Password(); has {
		u.User = url.User(u.User.Username())
	}
	secrets, pairs := secretParameters, u.RawQuery
	switch {
	case asEarlier:
		secrets = earlierSecretParameters
	case e == dbselectv1.Engine_ENGINE_MONGODB:
		// Its driver takes either between two parameters.
		pairs = strings.ReplaceAll(pairs, ";", "&")
	}
	query, _ := url.ParseQuery(pairs)
	// A pair with a ; in it is in no query, and encoding the rest leaves it out.
	redacted := !asEarlier && slices.ContainsFunc(strings.FieldsFunc(pairs, func(r rune) bool { return r == '&' || r == ';' }), func(pair string) bool {
		key, _, _ := strings.Cut(pair, "=")
		key, err := url.QueryUnescape(key)
		return err == nil && slices.Contains(secrets, strings.ToLower(key))
	})
	for key, values := range query {
		switch name := strings.ToLower(key); {
		case slices.Contains(secrets, name):
			query.Del(key)
			redacted = true
		case name == "http_proxy" && !asEarlier:
			for i, value := range values {
				if proxy, holds := redactProxy(value); holds {
					values[i], redacted = proxy, true
				}
			}
		}
	}
	if redacted {
		u.RawQuery = query.Encode()
	}
	return u.String(), nil
}

// redactProxy is a proxy's URL without its password, and whether it may have held one.
func redactProxy(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", true
	}
	if _, has := u.User.Password(); !has {
		return raw, false
	}
	u.User = url.User(u.User.Username())
	return u.String(), true
}

// redactKeywordValue drops the password pairs of libpq's "key=value key='quoted value'" form.
func redactKeywordValue(dsn string) (string, error) {
	const space = " \t\r\n"
	var kept []string
	rest := strings.TrimLeft(dsn, space)
	for rest != "" {
		key, after, found := strings.Cut(rest, "=")
		if !found {
			return "", ErrUnreadableURL
		}
		after = strings.TrimLeft(after, space)
		end := 0
		if strings.HasPrefix(after, "'") {
			for end = 1; end < len(after) && after[end] != '\''; end++ {
				if after[end] == '\\' {
					end++
				}
			}
			if end >= len(after) {
				return "", ErrUnreadableURL
			}
			end++
		} else {
			for ; end < len(after) && !strings.ContainsRune(space, rune(after[end])); end++ {
				if after[end] == '\\' {
					end++
				}
			}
			end = min(end, len(after))
		}
		if key = strings.TrimSpace(key); key != "password" && key != "sslpassword" {
			kept = append(kept, key+"="+after[:end])
		}
		rest = strings.TrimLeft(after[end:], space)
	}
	return strings.Join(kept, " "), nil
}
