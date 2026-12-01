package fbhttp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/users"
)

func commandServer(t *testing.T, perm users.Permissions, enableExec bool) (*httptest.Server, string) {
	t.Helper()
	key := []byte("test-signing-key")
	st := scopedUserStorage(t, t.TempDir(), perm, key)
	srv := httptest.NewServer(handle(commandsHandler, "/api/command", st, &settings.Server{EnableExec: enableExec}))
	t.Cleanup(srv.Close)
	return srv, signToken(t, perm, key)
}

func dialCommand(t *testing.T, srv *httptest.Server, token string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/command/"
	return websocket.DefaultDialer.Dial(url, http.Header{"X-Auth": {token}})
}

// Regression for GHSA-39cx-23x9-5c8p: the handler upgraded the socket and
// read a whole message, of any size, before checking that the user may run
// commands at all.
func TestGHSA_39cx_CommandRejectedBeforeUpgrade(t *testing.T) {
	cases := []struct {
		name       string
		perm       users.Permissions
		enableExec bool
	}{
		{"no execute permission", users.Permissions{}, true},
		{"exec disabled", users.Permissions{Execute: true}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, token := commandServer(t, tc.perm, tc.enableExec)
			conn, resp, err := dialCommand(t, srv, token)
			if err == nil {
				conn.Close()
				t.Fatal("VULNERABLE: websocket upgraded for an unauthorized user")
			}
			if resp == nil || resp.StatusCode != http.StatusForbidden {
				t.Fatalf("handshake status = %v, want 403", resp)
			}
		})
	}
}

func TestGHSA_39cx_CommandMessageSizeCapped(t *testing.T) {
	srv, token := commandServer(t, users.Permissions{Execute: true}, true)
	conn, _, err := dialCommand(t, srv, token)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if err := conn.WriteMessage(websocket.TextMessage, []byte(strings.Repeat("a", wsMaxCommandBytes+1))); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, msg, err := conn.ReadMessage()
	if err == nil {
		t.Fatalf("server accepted an oversized command and replied %q", msg)
	}
}
