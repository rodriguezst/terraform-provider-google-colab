// Command colab-auth creates separate authorized-user ADC for the Colab provider.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	randv2 "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"golang.org/x/term"
	api "google.golang.org/api/colaboratory/v1beta"
)

func main() {
	client := flag.String("client-id-file", "", "Google Desktop app OAuth client JSON (required)")
	output := flag.String("output", "", "new ADC file (default $HOME/.config/colab/colab-adc.json)")
	port := flag.Uint("port", 0, "127.0.0.1 callback port for SSH forwarding (default random)")
	manual := flag.Bool("manual", false, "paste the full loopback redirect URL from a browser on another machine")
	flag.Parse()
	if *client == "" || *port > 65535 || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if *output == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fail(errors.New("cannot locate home directory, specify --output"))
		}
		*output = filepath.Join(home, ".config", "colab", "colab-adc.json")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var input io.Reader
	if *manual {
		input = os.Stdin
	}
	if err := login(ctx, *client, *output, *port, os.Stderr, input); err != nil {
		fail(err)
	}
	fmt.Fprintf(os.Stderr, "Saved Colab-only credentials to %q. Set GOOGLE_APPLICATION_CREDENTIALS to this file's path on the provisioner.\n", *output)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "colab-auth:", err)
	os.Exit(1)
}

type desktopClient struct {
	ID      string `json:"client_id"`
	Secret  string `json:"client_secret"`
	Project string `json:"project_id"`
}

type credentials struct {
	Type         string `json:"type"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
	QuotaProject string `json:"quota_project_id"`
}

func login(ctx context.Context, clientPath, output string, port uint, terminal io.Writer, input io.Reader) error {
	data, err := os.ReadFile(clientPath)
	if err != nil {
		return err
	}
	var file struct {
		Installed desktopClient `json:"installed"`
	}
	if json.Unmarshal(data, &file) != nil || file.Installed.ID == "" || file.Installed.Secret == "" || file.Installed.Project == "" {
		return errors.New("expected a Google Desktop app OAuth JSON with installed.client_id, client_secret and project_id")
	}
	if _, err := os.Lstat(output); err == nil {
		return fmt.Errorf("%q already exists, choose another --output", output)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(output), 0700); err != nil {
		return err
	}

	// Never use authorization or token endpoints supplied in the input file.
	cfg := &oauth2.Config{
		ClientID: file.Installed.ID, ClientSecret: file.Installed.Secret,
		Endpoint: google.Endpoint, Scopes: []string{api.ColaboratoryScope},
	}
	verifier := oauth2.GenerateVerifier()
	code, err := authorize(ctx, cfg, port, verifier, terminal, input)
	if err != nil {
		return err
	}
	token, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		// OAuth errors can contain raw response bodies and credentials.
		return errors.New("Google token exchange failed, check the desktop client and try signing in again")
	}
	if err := checkScope(token); err != nil {
		return err
	}
	if token.RefreshToken == "" {
		return errors.New("Google returned no refresh token, grant offline access and try again")
	}
	// Exercise the exact grant that the provisioner will use, without a scope override.
	refreshed, err := cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: token.RefreshToken}).Token()
	if err != nil {
		return errors.New("Google token refresh failed, no credentials saved")
	}
	if err := checkScope(refreshed); err != nil {
		return err
	}
	return save(output, credentials{
		Type: "authorized_user", ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret,
		RefreshToken: refreshed.RefreshToken, QuotaProject: file.Installed.Project,
	})
}

func checkScope(token *oauth2.Token) error {
	scope, _ := token.Extra("scope").(string)
	if strings.TrimSpace(scope) != api.ColaboratoryScope {
		return errors.New("Google did not confirm exactly the Colab scope, no credentials saved. Check the app's grants in your Google Account")
	}
	return nil
}

// Publish a complete, private file without ever replacing an existing path.
func save(path string, adc credentials) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".colab-adc-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	writeErr := json.NewEncoder(f).Encode(adc)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Link(f.Name(), path)
}

func authorize(ctx context.Context, cfg *oauth2.Config, port uint, verifier string, terminal io.Writer, input io.Reader) (string, error) {
	// Manual mode uses the same Desktop redirect URI, without binding a port
	// on the remote machine. The port is public in the authorization URL.
	var listener net.Listener
	var addr string
	if input != nil {
		if port == 0 {
			port = 49152 + randv2.UintN(16384)
		}
		addr = fmt.Sprintf("127.0.0.1:%d", port)
	} else {
		var err error
		listener, err = net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return "", err
		}
		addr = listener.Addr().String()
	}
	cfg.RedirectURL = "http://" + addr + "/"
	state := rand.Text()
	link := cfg.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent"),
		oauth2.S256ChallengeOption(verifier))
	if input != nil {
		fmt.Fprintf(terminal, "Open this URL in a trusted browser (10 minute timeout):\n%s\n", link)
		fmt.Fprintf(terminal, "A connection error at %s is expected. Paste the full redirect URL here and press Enter: ", addr)
		raw, err := readRedirect(ctx, input)
		fmt.Fprintln(terminal)
		if err != nil {
			return "", err
		}
		return parseRedirect(raw, cfg.RedirectURL, state)
	}

	codes := make(chan string, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		code, err := parseRedirect("http://"+r.Host+r.RequestURI, cfg.RedirectURL, state)
		if r.Method != http.MethodGet || err == errInvalidRedirect {
			http.Error(w, "Invalid OAuth callback.", http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, "Authorization failed. Return to the terminal.", http.StatusBadRequest)
		} else {
			fmt.Fprintln(w, "Response received. Close this tab and check the terminal for the result.")
		}
		select {
		case codes <- code:
		default:
		}
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	defer func() {
		// Allow the browser to receive the response before closing the listener.
		shutdown, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if server.Shutdown(shutdown) != nil {
			server.Close()
		}
	}()

	fmt.Fprintf(terminal, "Open this URL in a trusted browser with access to %s (10 minute timeout):\n%s\n", addr, link)
	select {
	case code := <-codes:
		if code == "" {
			return "", errDenied
		}
		return code, nil
	case err := <-stopped:
		return "", err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

var (
	errInvalidRedirect = errors.New("invalid redirect URL, use the full 127.0.0.1 URL from this login")
	errDenied          = errors.New("Google authorization denied or missing code")
)

// Never echo a pasted URL or return parser errors containing the authorization code.
func parseRedirect(raw, redirect, state string) (string, error) {
	base, query, ok := strings.Cut(strings.TrimSpace(raw), "?")
	if !ok || base != redirect || strings.Contains(query, "#") {
		return "", errInvalidRedirect
	}
	q, err := url.ParseQuery(query)
	if err != nil || len(q["state"]) != 1 || q.Get("state") != state || len(q["code"]) > 1 {
		return "", errInvalidRedirect
	}
	if q.Has("error") || q.Get("code") == "" {
		return "", errDenied
	}
	return q.Get("code"), nil
}

func readRedirect(ctx context.Context, input io.Reader) (string, error) {
	var read func() string
	if f, ok := input.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fd := int(f.Fd())
		original, err := term.GetState(fd)
		if err != nil {
			return "", errors.New("cannot protect terminal input")
		}
		// ReadPassword cannot be interrupted directly on timeout or Ctrl+C.
		defer term.Restore(fd, original)
		read = func() string {
			b, err := term.ReadPassword(fd)
			if err != nil {
				return ""
			}
			return string(b)
		}
	} else {
		read = func() string {
			scanner := bufio.NewScanner(input)
			if !scanner.Scan() {
				return ""
			}
			return scanner.Text()
		}
	}
	line := make(chan string, 1)
	go func() { line <- read() }()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case raw := <-line:
		if raw == "" {
			return "", errors.New("no redirect URL received")
		}
		return raw, nil
	}
}
