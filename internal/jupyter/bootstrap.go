// Package jupyter runs a single noninteractive bootstrap on a new Colab VM.
package jupyter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
	api "google.golang.org/api/colaboratory/v1beta"
)

const proxyHeader = "X-Colab-Runtime-Proxy-Token"

func Run(ctx context.Context, info *api.ConnectionInfo, script string) error {
	return run(ctx, http.DefaultTransport, info, script)
}

func run(ctx context.Context, transport http.RoundTripper, info *api.ConnectionInfo, script string) error {
	if info == nil || info.Token == "" {
		return errors.New("missing Colab runtime proxy credentials")
	}
	base, err := url.Parse(info.Url)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil {
		return errors.New("invalid Colab HTTPS runtime URL")
	}
	// Never send OAuth credentials to Jupyter or follow redirects with the proxy token.
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	kernels := base.JoinPath("api", "kernels")
	id, err := startKernel(ctx, client, kernels, info.Token)
	if err != nil {
		return err
	}

	session := uuid.NewString()
	channels := kernels.JoinPath(id, "channels")
	query := channels.Query()
	query.Set("session_id", session)
	channels.RawQuery = query.Encode()
	headers := make(http.Header)
	headers.Set(proxyHeader, info.Token)
	conn, res, err := websocket.Dial(ctx, channels.String(), &websocket.DialOptions{HTTPClient: client, HTTPHeader: headers})
	if err != nil {
		if res != nil {
			return fmt.Errorf("open Jupyter channels: HTTP %d", res.StatusCode)
		}
		return errors.New("could not connect to Jupyter channels over WebSocket")
	}
	defer conn.CloseNow()
	conn.SetReadLimit(4 << 20)
	return execute(ctx, conn, session, script)
}

func startKernel(ctx context.Context, client *http.Client, endpoint *url.URL, token string) (string, error) {
	// Colab may finish allocation before the Jupyter proxy is serving requests.
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader("{}"))
		if err != nil {
			return "", errors.New("invalid kernel request")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(proxyHeader, token)
		res, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", errors.New("failed to contact Colab's Jupyter server")
		}
		if res.StatusCode == http.StatusCreated || res.StatusCode == http.StatusOK {
			var kernel struct {
				ID string `json:"id"`
			}
			err = json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&kernel)
			res.Body.Close()
			if err != nil || kernel.ID == "" || strings.ContainsAny(kernel.ID, "/.") {
				return "", errors.New("invalid Jupyter kernel ID")
			}
			return kernel.ID, nil
		}
		res.Body.Close()
		switch res.StatusCode {
		case 404, 429, 502, 503, 504:
			select {
			case <-ctx.Done():
				return "", fmt.Errorf("waiting for Jupyter (HTTP %d): %w", res.StatusCode, ctx.Err())
			case <-time.After(2 * time.Second):
			}
		default:
			return "", fmt.Errorf("start Jupyter kernel: HTTP %d", res.StatusCode)
		}
	}
}

func execute(ctx context.Context, conn *websocket.Conn, session, script string) error {
	// Pass Bash source on stdin so it never appears in the process arguments.
	code := `import base64, subprocess
subprocess.run(["bash"], input=base64.b64decode("` + base64.StdEncoding.EncodeToString([]byte(script)) + `"), check=True, start_new_session=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)`
	id := uuid.NewString()
	msg := map[string]any{
		"channel":       "shell",
		"header":        map[string]string{"msg_id": id, "session": session, "username": "terraform", "date": time.Now().UTC().Format(time.RFC3339Nano), "msg_type": "execute_request", "version": "5.3"},
		"parent_header": map[string]any{}, "metadata": map[string]any{}, "buffers": []any{},
		"content": map[string]any{"code": code, "silent": true, "store_history": false, "allow_stdin": false, "user_expressions": map[string]any{}, "stop_on_error": true},
	}
	if err := wsjson.Write(ctx, conn, msg); err != nil {
		return errors.New("could not submit Jupyter startup request")
	}
	// Do not retry after submission or include notebook output in diagnostics.
	for {
		var reply struct {
			Header struct {
				Type string `json:"msg_type"`
			} `json:"header"`
			Parent struct {
				ID string `json:"msg_id"`
			} `json:"parent_header"`
			Content struct {
				Status string `json:"status"`
			} `json:"content"`
		}
		if err := wsjson.Read(ctx, conn, &reply); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("Jupyter disconnected before acknowledging the startup script")
		}
		if reply.Parent.ID != id || reply.Header.Type != "execute_reply" {
			continue
		}
		if reply.Content.Status != "ok" {
			return errors.New("Jupyter startup script failed (output suppressed to protect secrets)")
		}
		return nil
	}
}
