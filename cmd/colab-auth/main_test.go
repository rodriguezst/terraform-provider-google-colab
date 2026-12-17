package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rodriguezst/terraform-provider-google-colab/internal/colab"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	api "google.golang.org/api/colaboratory/v1beta"
)

const desktop = `{"installed":{"client_id":"test-id","client_secret":"private-secret","project_id":"test-project","token_uri":"https://invalid.example/token","auth_uri":"https://invalid.example/login"}}`

func clientFile(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "client.json")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type browser func(string)

func (b browser) Write(p []byte) (int, error) {
	b(string(p))
	return len(p), nil
}

func TestLogin(t *testing.T) {
	const scope = api.ColaboratoryScope
	const broad = scope + " https://www.googleapis.com/auth/cloud-platform"
	for _, tc := range []struct {
		name, grant, refresh, wantErr string
	}{
		{"success", scope, scope, ""},
		{"manual", scope, scope, ""},
		{"denied", "", "", "denied"},
		{"exchange failed", "", "", "exchange failed"},
		{"no refresh token", scope, "", "no refresh token"},
		{"missing scope", "", "", "exactly the Colab scope"},
		{"extra scope", broad, "", "exactly the Colab scope"},
		{"refresh failed", scope, "", "refresh failed"},
		{"refresh missing scope", scope, "", "exactly the Colab scope"},
		{"refresh broadened", scope, broad, "exactly the Colab scope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			out := filepath.Join(t.TempDir(), "private", "adc.json")
			var challenge, redirect string
			var grants []string
			client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				if r.Method != "POST" || r.URL.String() != google.Endpoint.TokenURL {
					t.Fatalf("unexpected token endpoint %v", r.URL)
				}
				if err := r.ParseForm(); err != nil {
					t.Fatal(err)
				}
				form := r.PostForm
				if form.Get("client_id") != "test-id" || form.Get("client_secret") != "private-secret" || form.Has("scope") {
					t.Fatal("wrong client or scope override")
				}
				grant := form.Get("grant_type")
				grants = append(grants, grant)
				body := map[string]string{"access_token": "private-access", "token_type": "Bearer"}
				status := http.StatusOK
				switch grant {
				case "authorization_code":
					if form.Get("redirect_uri") != redirect || form.Get("code") != "private-code" ||
						oauth2.S256ChallengeFromVerifier(form.Get("code_verifier")) != challenge {
						t.Fatal("wrong code, redirect or PKCE verifier")
					}
					body["scope"] = tc.grant
					if tc.name != "no refresh token" {
						body["refresh_token"] = "private-refresh"
					}
					if tc.name == "exchange failed" {
						status = http.StatusBadRequest
					}
				case "refresh_token":
					if form.Get("refresh_token") != "private-refresh" {
						t.Fatal("missing refresh token")
					}
					body["scope"] = tc.refresh
					if tc.name == "refresh failed" {
						status = http.StatusBadRequest
					}
				default:
					t.Fatalf("unexpected grant %q", grant)
				}
				data, _ := json.Marshal(body)
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
			})}
			ctx = context.WithValue(ctx, oauth2.HTTPClient, client)
			var input io.Reader
			var paste strings.Reader
			if tc.name == "manual" {
				input = &paste
			}
			terminal := browser(func(message string) {
				if input != nil && (message == "\n" || strings.HasPrefix(message, "A connection error")) {
					return
				}
				_, link, ok := strings.Cut(message, "\n")
				if !ok || strings.Contains(message, "private-") || !strings.HasPrefix(link, google.Endpoint.AuthURL+"?") {
					t.Fatal("unexpected browser instructions")
				}
				auth, err := url.Parse(strings.TrimSpace(link))
				if err != nil {
					t.Fatal(err)
				}
				q := auth.Query()
				state := q.Get("state")
				challenge, redirect = q.Get("code_challenge"), q.Get("redirect_uri")
				if q.Get("scope") != scope || q.Get("access_type") != "offline" || q.Get("prompt") != "consent" ||
					q.Get("code_challenge_method") != "S256" || len(challenge) != 43 || len(state) < 20 ||
					!strings.HasPrefix(redirect, "http://127.0.0.1:") || q.Get("include_granted_scopes") == "true" {
					t.Fatal("unsafe authorization request")
				}
				if input != nil {
					paste.Reset(redirect + "?state=" + state + "&code=private%2Dcode&scope=" + url.QueryEscape(scope) + "\r\n")
					return
				}
				callback(t, redirect+"?state=wrong&code=private-foreign", 400)
				if tc.name == "denied" {
					callback(t, redirect+"?state="+state+"&error=access_denied&error_description=private-data", 400)
				} else {
					callback(t, redirect+"?state="+state+"&code=private-code", 200)
				}
			})
			err := login(ctx, clientFile(t, desktop), out, 0, terminal, input)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || strings.Contains(err.Error(), "private-") {
					t.Fatalf("unexpected error %v", err)
				}
				if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("credentials saved despite authorization failure")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(out)
			if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
				t.Fatalf("expected private ADC file: %v %v", info, err)
			}
			data, err := os.ReadFile(out)
			var adc credentials
			if err != nil || json.Unmarshal(data, &adc) != nil || adc.QuotaProject != "test-project" || adc.Type != "authorized_user" || strings.Contains(string(data), "private-access") {
				t.Fatal("unexpected ADC contents")
			}

			// Exercise Google's ADC lookup and refresh with only the generated file.
			t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", out)
			creds, err := google.FindDefaultCredentials(ctx, scope)
			if err != nil {
				t.Fatal(err)
			}
			token, err := creds.TokenSource.Token()
			if err != nil || token.AccessToken != "private-access" || strings.Join(grants, ",") != "authorization_code,refresh_token,refresh_token" {
				t.Fatalf("ADC refresh failed: %v, grants %v", err, grants)
			}
			if _, err := colab.New(ctx, ""); err != nil {
				t.Fatalf("provider rejected ADC: %v", err)
			}
		})
	}
}

func callback(t *testing.T, address string, want int) {
	t.Helper()
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want || strings.Contains(string(body), "private-") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("invalid callback response %v: %v", resp.StatusCode, err)
	}
}

func TestRejectInvalidClientAndExistingOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "adc.json")
	for _, data := range []string{`{"web":{}}`, `{"type":"authorized_user"}`, `{"installed":{"client_id":"id"}}`, "invalid"} {
		if err := login(t.Context(), clientFile(t, data), path, 0, io.Discard, nil); err == nil || !strings.Contains(err.Error(), "Desktop app") {
			t.Fatalf("expected desktop client validation, got %v", err)
		}
	}
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := login(t.Context(), clientFile(t, desktop), path, 0, io.Discard, nil); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected output conflict, got %v", err)
	}
	if err := save(path, credentials{}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected atomic output conflict, got %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "original" {
		t.Fatal("overwrote existing credentials")
	}
}

func TestCancelLogin(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out := filepath.Join(t.TempDir(), "adc.json")
	err := login(ctx, clientFile(t, desktop), out, 0, browser(func(string) { cancel() }), nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(fmt.Errorf("expected cancellation: %w", err))
	}
}

func TestRedirectValidation(t *testing.T) {
	const redirect = "http://127.0.0.1:51000/"
	const query = "?state=valid&code=private-code"
	for _, raw := range []string{
		"private-code",
		"https://127.0.0.1:51000/" + query,
		"http://localhost:51000/" + query,
		"http://127.0.0.1:51001/" + query,
		"http://user@127.0.0.1:51000/" + query,
		redirect + "some/path" + query,
		redirect + "?state=wrong&code=private-code",
		redirect + "?code=private-code",
		redirect + query + "&code=duplicate",
		redirect + query + "&state=duplicate",
		redirect + query + "#fragment",
		redirect + query + "%zz",
	} {
		if code, err := parseRedirect(raw, redirect, "valid"); code != "" || err != errInvalidRedirect {
			t.Fatal("invalid redirect was accepted or its contents leaked")
		}
	}
	for _, query := range []string{"?state=valid", "?state=valid&code=private-code&error=access_denied"} {
		if code, err := parseRedirect(redirect+query, redirect, "valid"); code != "" || err != errDenied {
			t.Fatal("missing or denied grant was accepted")
		}
	}
}

func TestManualInput(t *testing.T) {
	if _, err := readRedirect(t.Context(), strings.NewReader("")); err == nil {
		t.Fatal("accepted empty input")
	}
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readRedirect(ctx, r); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected cancellation result: %v", err)
	}
}
