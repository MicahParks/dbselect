package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func TestListTnsAliases(t *testing.T) {
	dir := t.TempDir()
	const tns = `# two databases
plain = (DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=db)(PORT=1521))(CONNECT_DATA=(SERVICE_NAME=FREEPDB1)))
secure = (DESCRIPTION=(ADDRESS=(PROTOCOL=TCPS)(HOST=localhost)(PORT=2485))(CONNECT_DATA=(SID=FREE)))
`
	if err := os.WriteFile(filepath.Join(dir, "tnsnames.ora"), []byte(tns), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TNS_ADMIN", "")
	b := start(t, sqliteConfig(newFile(t))).browser(t)
	list := func(tnsAdmin, wallet string) (*dbselectv1.ListTnsAliasesResponse, error) {
		return b.db.ListTnsAliases(t.Context(), dbselectv1.ListTnsAliasesRequest_builder{
			TnsAdmin: proto.String(tnsAdmin),
			Wallet:   proto.String(wallet),
		}.Build())
	}
	for name, req := range map[string][2]string{"its own directory": {dir, ""}, "the wallet's directory": {"", dir}} {
		t.Run(name, func(t *testing.T) {
			resp, err := list(req[0], req[1])
			if err != nil {
				t.Fatal(err)
			}
			aliases := resp.GetAliases()
			if resp.GetPath() != filepath.Join(dir, "tnsnames.ora") || len(aliases) != 2 ||
				aliases[0].GetName() != "plain" || aliases[0].GetTls() || aliases[0].GetService() != "FREEPDB1" ||
				aliases[1].GetName() != "secure" || !aliases[1].GetTls() || aliases[1].GetPort() != 2485 || aliases[1].GetService() != "FREE" {
				t.Errorf("ListTnsAliases = %s, %v", resp.GetPath(), aliases)
			}
		})
	}
	refused := map[string]struct {
		tnsAdmin string
		wantCode connect.Code
		wantText string
	}{
		"no directory":    {wantCode: connect.CodeFailedPrecondition, wantText: "set TNS_ADMIN"},
		"no tnsnames.ora": {tnsAdmin: t.TempDir(), wantCode: connect.CodeNotFound, wantText: "there is no "},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			_, err := list(tt.tnsAdmin, "")
			wantCode(t, err, tt.wantCode)
			if !strings.Contains(err.Error(), tt.wantText) {
				t.Errorf("err = %v, want containing %q", err, tt.wantText)
			}
		})
	}
}

func TestSaveOracleTarget(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	oracle := dbselectv1.OracleTarget_builder{TnsAlias: proto.String("secure"), Wallet: proto.String("/wallets/prod")}.Build()
	entry := dbselectv1.SavedConnection_builder{
		Name: proto.String("prod"),
		Fields: dbselectv1.ConnectionFields_builder{
			Engine: dbselectv1.Engine_ENGINE_ORACLE.Enum(),
			Server: dbselectv1.ServerTarget_builder{
				Username: proto.String("app"),
				TlsMode:  proto.String("verify"),
				Oracle:   oracle,
			}.Build(),
		}.Build(),
	}.Build()
	if _, err := b.configs.CreateSavedConnection(t.Context(), dbselectv1.CreateSavedConnectionRequest_builder{Connection: entry}.Build()); err != nil {
		t.Fatal(err)
	}
	whole, err := b.configs.GetSavedConnection(t.Context(), dbselectv1.GetSavedConnectionRequest_builder{Name: proto.String("prod")}.Build())
	if err != nil {
		t.Fatal(err)
	}
	server := whole.GetConnection().GetFields().GetServer()
	if got := server.GetOracle(); got.GetTnsAlias() != "secure" || got.GetWallet() != "/wallets/prod" || got.GetTnsAdmin() != "" || server.GetHost() != "" || server.GetPort() != 0 {
		t.Errorf("the saved entry = %v", server)
	}
	data, err := os.ReadFile(s.store.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"tnsAlias": "secure"`) || !strings.Contains(string(data), `"wallet": "/wallets/prod"`) {
		t.Errorf("the config file lacks the oracle key:\n%s", data)
	}

	entry.GetFields().GetServer().SetTlsMode("")
	_, err = b.configs.CreateSavedConnection(t.Context(), dbselectv1.CreateSavedConnectionRequest_builder{Connection: entry}.Build())
	wantCode(t, err, connect.CodeAlreadyExists)
	entry.SetName("plain")
	_, err = b.configs.CreateSavedConnection(t.Context(), dbselectv1.CreateSavedConnectionRequest_builder{Connection: entry}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	if !strings.Contains(err.Error(), "oracle.wallet holds the certificates of TCPS") {
		t.Errorf("err = %v", err)
	}
}
