package service

import (
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

func savedProtos(connections []config.Connection) []*dbselectv1.SavedConnection {
	out := make([]*dbselectv1.SavedConnection, 0, len(connections))
	for _, conn := range connections {
		out = append(out, savedProto(conn, false))
	}
	return out
}

// savedProto is a config entry as the API carries it. Without secrets its password is left out and its URL,
// which may embed one, is empty. Its password command is no secret.
func savedProto(c config.Connection, secrets bool) *dbselectv1.SavedConnection {
	b := dbselectv1.SavedConnection_builder{
		Name:            proto.String(c.Name),
		ReadOnly:        proto.Bool(c.ReadOnly),
		Pooler:          proto.Bool(c.Pooler),
		Engine:          c.EngineOf().Enum(),
		McpAccess:       mcpAccess[c.MCP].Enum(),
		PasswordStore:   storeOf(c.PasswordCommand, c.PasswordStore).Enum(),
		PasswordCommand: c.PasswordCommand,
		Color:           proto.String(c.Color),
		ConfirmWrites:   proto.Bool(c.ConfirmWrites),
		ImportedFrom:    externalTools[c.ImportedFrom].Enum(),
		Kind:            proto.String(c.Kind),
	}
	switch {
	case c.URL != "":
		b.Url = proto.String("")
		if secrets {
			b.Url = proto.String(c.URL)
		}
	case c.Files != nil:
		files := config.DataFilesProto(c.Files)
		if secrets && c.Certified() {
			files[0].GetBackup().SetPassword(c.Password)
		}
		b.Fields = dbselectv1.ConnectionFields_builder{Engine: c.EngineOf().Enum(), Files: dbselectv1.DataFiles_builder{Files: files}.Build()}.Build()
	case c.File != "":
		fields := dbselectv1.ConnectionFields_builder{Engine: c.EngineOf().Enum(), File: proto.String(c.File)}
		if secrets {
			fields.FilePassword = proto.String(c.Password)
		}
		b.Fields = fields.Build()
	default:
		server := dbselectv1.ServerTarget_builder{
			Host:              proto.String(c.Host),
			Port:              proto.Uint32(c.Port),
			Database:          proto.String(c.Database),
			Username:          proto.String(c.Username),
			TlsMode:           proto.String(c.TLSMode),
			Protocol:          proto.String(c.Protocol),
			Kerberos:          kerberosProto(c.Kerberos),
			Oracle:            oracleProto(c.Oracle),
			Jwt:               proto.Bool(c.JWT),
			ClientCertificate: clientCertificateProto(c.ClientCertificate),
			Aws:               awsProto(c.AWS),
			ApiKey:            proto.Bool(c.APIKey),
		}
		if secrets {
			server.Password = proto.String(c.Password)
		}
		b.Fields = dbselectv1.ConnectionFields_builder{Engine: c.EngineOf().Enum(), Server: server.Build()}.Build()
	}
	if c.SSH != nil {
		tunnel := dbselectv1.SshTunnel_builder{
			Host: proto.String(c.SSH.Host),
			Port: proto.Uint32(c.SSH.Port),
			User: proto.String(c.SSH.User),
			Jump: c.SSH.Jump,
		}
		if k := c.SSH.KeyFile; k != nil {
			key := dbselectv1.SshKeyFile_builder{
				Path:              proto.String(k.Path),
				PassphraseStore:   storeOf(k.PassphraseCommand, k.PassphraseStore).Enum(),
				PassphraseCommand: k.PassphraseCommand,
			}
			if secrets {
				key.Passphrase = proto.String(k.Passphrase)
			}
			tunnel.KeyFile = key.Build()
		}
		if p := c.SSH.Password; p != nil {
			password := dbselectv1.SshPassword_builder{
				PasswordStore:   storeOf(p.PasswordCommand, p.PasswordStore).Enum(),
				PasswordCommand: p.PasswordCommand,
			}
			if secrets {
				password.Password = proto.String(p.Password)
			}
			tunnel.Password = password.Build()
		}
		b.Ssh = tunnel.Build()
	}
	if l := c.MCPLogin; l != nil {
		login := dbselectv1.McpLogin_builder{
			Username:        proto.String(l.Username),
			PasswordStore:   storeOf(l.PasswordCommand, l.PasswordStore).Enum(),
			PasswordCommand: l.PasswordCommand,
		}
		if secrets {
			login.Password = proto.String(l.Password)
		}
		b.McpLogin = login.Build()
	}
	return b.Build()
}

// storeOf is where a secret is kept, as the API names it: its command, else its store.
func storeOf(command []string, store string) dbselectv1.PasswordStore {
	if command != nil {
		return dbselectv1.PasswordStore_PASSWORD_STORE_COMMAND
	}
	return passwordStores[store]
}

// mcpAccess is each value of a connection's mcp key as the API carries it.
var mcpAccess = map[string]dbselectv1.McpAccess{
	"":                      dbselectv1.McpAccess_MCP_ACCESS_UNSPECIFIED,
	config.MCPReadOnly:      dbselectv1.McpAccess_MCP_ACCESS_READ_ONLY,
	config.MCPApproveWrites: dbselectv1.McpAccess_MCP_ACCESS_APPROVE_WRITES,
	config.MCPReadWrite:     dbselectv1.McpAccess_MCP_ACCESS_READ_WRITE,
}

// passwordStores is each value of a connection's passwordStore key as the API carries it. An entry with a
// passwordCommand has no such key: storeOf names its store.
var passwordStores = map[string]dbselectv1.PasswordStore{
	"":                          dbselectv1.PasswordStore_PASSWORD_STORE_UNSPECIFIED,
	config.PasswordStoreKeyring: dbselectv1.PasswordStore_PASSWORD_STORE_KEYRING,
}

// storeConfig is a secret's store and command as the config file keeps them, word naming the secret: a password
// or a passphrase.
func storeConfig(word string, store dbselectv1.PasswordStore, command []string) (string, []string, error) {
	switch {
	case store == dbselectv1.PasswordStore_PASSWORD_STORE_COMMAND:
		if len(command) == 0 {
			return "", nil, connect.NewError(connect.CodeInvalidArgument, "the command is empty: enter the command that prints the "+word)
		}
		return "", command, nil
	case len(command) > 0:
		return "", nil, connect.NewError(connect.CodeInvalidArgument, "a "+word+" command is set only with the command as the "+word+"'s store")
	}
	return keyOf(passwordStores, store), nil, nil
}

// trimmed is values with the blanks around each taken off and the empty ones dropped.
func trimmed(values []string) []string {
	var out []string
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

// savedConfig is the config entry a request describes, carrying its secret whatever store it names. The config's
// own rules are checked when it is saved.
func savedConfig(msg *dbselectv1.SavedConnection) (config.Connection, error) {
	c := config.Connection{
		Name:          strings.TrimSpace(msg.GetName()),
		ReadOnly:      msg.GetReadOnly(),
		Pooler:        msg.GetPooler(),
		Color:         strings.ToLower(strings.TrimSpace(msg.GetColor())),
		ConfirmWrites: msg.GetConfirmWrites(),
		Kind:          strings.TrimSpace(msg.GetKind()),
	}
	if c.Name == "" {
		return config.Connection{}, connect.NewError(connect.CodeInvalidArgument, "a saved connection needs a name")
	}
	c.MCP = keyOf(mcpAccess, msg.GetMcpAccess())
	var err error
	if c.PasswordStore, c.PasswordCommand, err = storeConfig("password", msg.GetPasswordStore(), msg.GetPasswordCommand()); err != nil {
		return config.Connection{}, err
	}
	if msg.HasMcpLogin() {
		l := msg.GetMcpLogin()
		login := config.Login{Username: strings.TrimSpace(l.GetUsername()), Password: l.GetPassword()}
		if login.PasswordStore, login.PasswordCommand, err = storeConfig("password", l.GetPasswordStore(), l.GetPasswordCommand()); err != nil {
			return config.Connection{}, err
		}
		c.MCPLogin = &login
	}
	switch msg.WhichSource() {
	case dbselectv1.SavedConnection_Url_case:
		c.URL = strings.TrimSpace(msg.GetUrl())
		if _, named := engine.OfScheme(c.URL); !named {
			c.Engine = engine.Name(msg.GetEngine())
		}
	case dbselectv1.SavedConnection_Fields_case:
		fields := msg.GetFields()
		if c.Engine = engine.Name(fields.GetEngine()); c.Engine == "" {
			return config.Connection{}, connect.NewError(connect.CodeInvalidArgument, "the fields name no engine")
		}
		switch fields.WhichTarget() {
		case dbselectv1.ConnectionFields_Server_case:
			server := fields.GetServer()
			c.Host = strings.TrimSpace(server.GetHost())
			c.Port = server.GetPort()
			c.Database = server.GetDatabase()
			c.Username = server.GetUsername()
			c.Password = server.GetPassword()
			c.TLSMode = server.GetTlsMode()
			c.Protocol = server.GetProtocol()
			kerberos, err := kerberosOf(server.GetKerberos())
			if err != nil {
				return config.Connection{}, err
			}
			c.Kerberos = kerberos
			c.Oracle = oracleOf(server.GetOracle())
			c.JWT = server.GetJwt()
			c.APIKey = server.GetApiKey()
			c.ClientCertificate = clientCertificateOf(server.GetClientCertificate())
			if server.GetAws().GetSessionToken() != "" {
				return config.Connection{}, connect.NewError(connect.CodeInvalidArgument, "a session token expires within hours, so it is not saved: Connect once with it, or save a profile, whose credentials the AWS CLI renews")
			}
			c.AWS = awsOf(server.GetAws())
		case dbselectv1.ConnectionFields_File_case:
			c.File, c.Password = strings.TrimSpace(fields.GetFile()), fields.GetFilePassword()
		case dbselectv1.ConnectionFields_Files_case:
			files := fields.GetFiles().GetFiles()
			c.Files = config.DataFilesOf(files)
			if c.Certified() {
				c.Password = files[0].GetBackup().GetPassword()
			}
		default:
			return config.Connection{}, connect.NewError(connect.CodeInvalidArgument, "the fields name no server and no file")
		}
	default:
		return config.Connection{}, connect.NewError(connect.CodeInvalidArgument, "a saved connection needs fields or a URL")
	}
	if tunnel := msg.GetSsh(); tunnel.GetHost() != "" {
		c.SSH = &config.SSH{Host: tunnel.GetHost(), Port: tunnel.GetPort(), User: tunnel.GetUser(), Jump: trimmed(tunnel.GetJump())}
		switch tunnel.WhichSignIn() {
		case dbselectv1.SshTunnel_KeyFile_case:
			k := tunnel.GetKeyFile()
			key := config.KeyFile{Path: strings.TrimSpace(k.GetPath()), Passphrase: k.GetPassphrase()}
			if key.PassphraseStore, key.PassphraseCommand, err = storeConfig("passphrase", k.GetPassphraseStore(), k.GetPassphraseCommand()); err != nil {
				return config.Connection{}, err
			}
			c.SSH.KeyFile = &key
		case dbselectv1.SshTunnel_Password_case:
			p := tunnel.GetPassword()
			password := config.SSHPassword{Password: p.GetPassword()}
			if password.PasswordStore, password.PasswordCommand, err = storeConfig("password", p.GetPasswordStore(), p.GetPasswordCommand()); err != nil {
				return config.Connection{}, err
			}
			c.SSH.Password = &password
		}
	}
	return c, nil
}
