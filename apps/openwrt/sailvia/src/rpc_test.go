package main

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestRPCRequestEnvelope(t *testing.T) {
	const invalid = "请求格式无效"
	const session = "00000000000000000000000000000000"
	tests := []struct {
		name, method, body string
		wantError          string
		wantNode           string
	}{
		{name: "status without body", method: "status"},
		{name: "status without parameters", method: "status", body: "{}"},
		{name: "status with rpcd metadata", method: "status", body: `{"ubus_rpc_session":"` + session + `"}`},
		{name: "unknown field", method: "status", body: `{"ubus_rpc_session":"` + session + `","extra":true}`, wantError: invalid},
		{name: "method with parameters and metadata", method: "select", body: `{"revision":7,"node":"Test HTTP","ubus_rpc_session":"` + session + `"}`, wantNode: "Test HTTP"},
		{name: "invalid parameter type", method: "select", body: `{"revision":"7","node":"Test HTTP","ubus_rpc_session":"` + session + `"}`, wantError: invalid},
		{name: "inspect never accepts file paths", method: "inspect", body: `{"revision":7,"path":"/tmp/other"}`, wantError: invalid},
		{name: "save never accepts raw UCI", method: "saveDraft", body: `{"revision":7,"config":"config global"}`, wantError: invalid},
		{name: "unknown nested parameter", method: "preview", body: `{"revision":7,"settings":{"unexpected":true},"ubus_rpc_session":"` + session + `"}`, wantError: invalid},
	}
	t.Run("shutdown blocks queued writes", func(t *testing.T) {
		s := service{stopping: true, statePath: filepath.Join(t.TempDir(), "state.json")}
		for _, operation := range []string{"apply", "rollback", "saveDraft", "select", "import", "refresh", "editFeed", "removeFeed"} {
			if _, err := s.handle(operation, input{}); err == nil || err.Error() != "Sailvia 正在停止" {
				t.Fatalf("shutdown did not stop %s before dispatch", operation)
			}
		}
	})
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := service{
				statePath: filepath.Join(t.TempDir(), "state.json"),
				state: State{
					Revision:     7,
					Subscription: Subscription{Nodes: subscriptionFixture(t)},
				},
			}
			w := httptest.NewRecorder()
			s.ServeHTTP(w, httptest.NewRequest("POST", "/"+tc.method, strings.NewReader(tc.body)))
			var response result
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response.OK != (tc.wantError == "") || response.Error != tc.wantError {
				t.Fatalf("response: %+v", response)
			}
			if s.state.PreferredNode != tc.wantNode {
				t.Fatalf("selected node: got %q, want %q", s.state.PreferredNode, tc.wantNode)
			}
		})
	}
}
