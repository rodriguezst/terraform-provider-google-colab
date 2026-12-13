package jupyter

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	api "google.golang.org/api/colaboratory/v1beta"
)

func TestBootstrap(t *testing.T) {
	const script = "echo 'private script'\n"
	for _, status := range []string{"ok", "error"} {
		t.Run(status, func(t *testing.T) {
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(proxyHeader) != "private token" || r.Header.Get("Authorization") != "" || strings.Contains(r.URL.RawQuery, "private") {
					t.Error("wrong proxy authentication")
				}
				switch r.URL.Path {
				case "/prefix/api/kernels":
					if r.Method != "POST" {
						t.Errorf("unexpected method %s", r.Method)
					}
					w.WriteHeader(http.StatusCreated)
					fmt.Fprint(w, `{"id":"test-kernel"}`)
				case "/prefix/api/kernels/test-kernel/channels":
					conn, err := websocket.Accept(w, r, nil)
					if err != nil {
						t.Error(err)
						return
					}
					defer conn.CloseNow()
					var msg struct {
						Header  map[string]string `json:"header"`
						Content struct {
							Code    string `json:"code"`
							Silent  bool   `json:"silent"`
							History bool   `json:"store_history"`
						} `json:"content"`
					}
					if err := wsjson.Read(r.Context(), conn, &msg); err != nil {
						t.Error(err)
						return
					}
					if msg.Header["msg_type"] != "execute_request" || msg.Header["session"] != r.URL.Query().Get("session_id") || msg.Header["msg_id"] == "" || !msg.Content.Silent || msg.Content.History || !strings.Contains(msg.Content.Code, base64.StdEncoding.EncodeToString([]byte(script))) {
						t.Error("invalid Jupyter execution request")
					}
					for _, id := range []string{"unrelated", msg.Header["msg_id"]} {
						result := status
						if id == "unrelated" {
							result = "error"
						}
						reply := map[string]any{
							"header":        map[string]string{"msg_type": "execute_reply"},
							"parent_header": map[string]string{"msg_id": id},
							"content":       map[string]string{"status": result, "evalue": "private error details"},
						}
						if err := wsjson.Write(r.Context(), conn, reply); err != nil {
							t.Error(err)
							return
						}
					}
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer s.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			err := run(ctx, s.Client().Transport, &api.ConnectionInfo{Url: s.URL + "/prefix/", Token: "private token"}, script)
			if (err == nil) != (status == "ok") || (err != nil && strings.Contains(err.Error(), "private")) {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

func TestProxyCredentialsStayOnHTTPSOrigin(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/kernels" {
			t.Error("followed a redirect with credentials")
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer s.Close()
	for _, endpoint := range []string{"http://example.invalid", s.URL} {
		err := run(t.Context(), s.Client().Transport, &api.ConnectionInfo{Url: endpoint, Token: "secret"}, "true")
		if err == nil {
			t.Fatal("expected insecure connection or redirect to fail")
		}
	}
}
