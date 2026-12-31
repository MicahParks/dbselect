package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/mcpserver"
)

// asks starts a server whose one connection has its writes approved, and an AI client's write that waits. answered
// is what the client is told in the end.
func asks(t *testing.T) (s *testServer, b *browser, watch func() *dbselectv1.Approval, answered <-chan string) {
	t.Helper()
	cfg := withMCP(sqliteConfig(newFile(t)))
	cfg.Connections[0].MCP = config.MCPApproveWrites
	s = start(t, cfg)
	b = s.browser(t)
	stream, err := b.approvals.WatchApprovals(t.Context(), &dbselectv1.WatchApprovalsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	watch = func() *dbselectv1.Approval {
		t.Helper()
		for {
			got, err := stream.Receive()
			if err != nil {
				t.Fatal(err)
			}
			if len(got.GetApprovals()) > 0 {
				return got.GetApprovals()[0]
			}
		}
	}
	told := make(chan string, 1)
	go func() {
		_, body := mcpCall(t, s, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"execute","arguments":{"connection":"notes","sql":"CREATE TABLE made (id int)"}}}`, map[string]string{"User-Agent": "robot/1.0 (test)"})
		told <- body
	}()
	return s, b, watch, told
}

func decide(a *dbselectv1.Approval, text string) *dbselectv1.DecideApprovalRequest {
	return dbselectv1.DecideApprovalRequest_builder{Id: proto.String(a.GetId()), Text: &text, Approve: &dbselectv1.ApproveDecision{}}.Build()
}

func TestDecideApproval(t *testing.T) {
	_, b, watch, answered := asks(t)
	a := watch()
	if a.GetConnection() != "notes" || a.GetClient() != "robot/1.0" || a.GetText() != "CREATE TABLE made (id int)" || a.GetState() != dbselectv1.ApprovalState_APPROVAL_STATE_WAITING {
		t.Errorf("the window is shown %v", a)
	}
	if left := a.GetExpireTime().AsTime().Sub(a.GetCreateTime().AsTime()); left <= 0 {
		t.Errorf("the request expires %v after it was made", left)
	}
	_, err := b.approvals.DecideApproval(t.Context(), decide(a, "SELECT 1"))
	wantCode(t, err, connect.CodeFailedPrecondition)
	_, err = b.approvals.DecideApproval(t.Context(), dbselectv1.DecideApprovalRequest_builder{Id: proto.String("made-up"), Approve: &dbselectv1.ApproveDecision{}}.Build())
	wantCode(t, err, connect.CodeNotFound)
	_, err = b.approvals.DecideApproval(t.Context(), dbselectv1.DecideApprovalRequest_builder{Id: proto.String(a.GetId())}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = b.approvals.StopApproval(t.Context(), dbselectv1.StopApprovalRequest_builder{Id: proto.String(a.GetId())}.Build())
	wantCode(t, err, connect.CodeFailedPrecondition)
	if _, err := b.approvals.DecideApproval(t.Context(), decide(a, a.GetText())); err != nil {
		t.Fatal(err)
	}
	if body := <-answered; !strings.Contains(body, `"command":"CREATE"`) || strings.Contains(body, `"isError":true`) || strings.Contains(body, a.GetId()) {
		t.Errorf("the client was told %s", body)
	}
	for a.GetState() != dbselectv1.ApprovalState_APPROVAL_STATE_DONE {
		a = watch()
	}
	if got := a.GetOutcomes(); len(got) != 1 || got[0].GetStatement() != 1 {
		t.Errorf("outcomes = %v", got)
	}
	_, err = b.approvals.DecideApproval(t.Context(), decide(a, a.GetText()))
	wantCode(t, err, connect.CodeFailedPrecondition)
}

// Only the app's own window reaches the approvals. The port AI clients call serves none of it, to a program with the
// token or without, whatever the path or the protocol of the request.
func TestApprovalsAreTheWindowsAlone(t *testing.T) {
	s, b, watch, answered := asks(t)
	a := watch()
	body := fmt.Sprintf(`{"id":%q,"text":%q,"approve":{}}`, a.GetId(), a.GetText())
	origin := strings.TrimSuffix(s.mcpURL(t), mcpserver.Path)
	token := map[string]string{"Authorization": "Bearer " + testToken}
	for _, procedure := range []string{dbselectv1connect.ApprovalServiceDecideApprovalProcedure, dbselectv1connect.ApprovalServiceWatchApprovalsProcedure, dbselectv1connect.ApprovalServiceStopApprovalProcedure} {
		for _, path := range []string{procedure, mcpserver.Path + procedure, mcpserver.Path + "/.." + procedure} {
			for name, header := range map[string]map[string]string{"with the token": token, "without": nil} {
				resp, got := post(t, origin+path, body, header, map[string]string{"Content-Type": "application/json"})
				if resp.StatusCode != http.StatusNotFound || strings.Contains(got, a.GetText()) {
					t.Errorf("%s %s: status = %d: %s", path, name, resp.StatusCode, got)
				}
			}
		}
	}
	// Nor does a call to the MCP server that names an approval's method, or a tool of that name.
	for _, message := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"dbselect.v1.ApprovalService/DecideApproval","params":` + body + `}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"decide_approval","arguments":` + body + `}}`,
	} {
		if _, got := mcpCall(t, s, message, nil); !strings.Contains(got, "unsupported") && !strings.Contains(got, "unknown tool") {
			t.Errorf("%s\nanswered %s", message, got)
		}
	}
	if _, err := b.approvals.DecideApproval(t.Context(), dbselectv1.DecideApprovalRequest_builder{Id: proto.String(a.GetId()), Refuse: dbselectv1.RefuseDecision_builder{Reason: proto.String("no")}.Build()}.Build()); err != nil {
		t.Errorf("the request no longer waited: %v", err)
	}
	if got := <-answered; !strings.Contains(got, "They said: no") {
		t.Errorf("the client was told %s", got)
	}
}

// A client whose write waits as dbSelect quits is told so, before its connection closes.
func TestQuittingAnswersWhatWaits(t *testing.T) {
	s, _, watch, answered := asks(t)
	watch()
	s.approvals.Close()
	s.mcp.Close()
	if got := <-answered; !strings.Contains(got, "dbSelect quit while the request waited") {
		t.Errorf("the client was told %s", got)
	}
}
