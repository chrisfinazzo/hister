// SPDX-License-Identifier: AGPL-3.0-or-later

package cmd

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/asciimoo/nogon/config"

	"github.com/charmbracelet/x/ansi"
	"gopkg.in/yaml.v3"
)

func TestSetupHelpShowsHybridScopeAndApplicableFlags(t *testing.T) {
	setupCmd.InitDefaultHelpFlag()
	flag := setupCmd.Flags().Lookup("help")
	previous, changed := flag.Value.String(), flag.Changed
	t.Cleanup(func() {
		if err := flag.Value.Set(previous); err != nil {
			t.Error(err)
		}
		flag.Changed = changed
	})
	out, err := executeSetup(t, strings.NewReader(""), "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Hybrid. Uses or can use both local Nogon state", "--config", "--server-url", "--token"} {
		if !strings.Contains(out, want) {
			t.Errorf("setup help omitted %q: %s", want, out)
		}
	}
	for _, flag := range []string{"--client-timeout", "--search-url"} {
		if strings.Contains(out, flag) {
			t.Errorf("setup help advertised the unused %s flag: %s", flag, out)
		}
	}
}

func TestSetupRequiresInteractiveTerminal(t *testing.T) {
	dir := t.TempDir()
	filename := filepath.Join(dir, "config.yml")
	t.Setenv("NOGON_DATA_DIR", filepath.Join(dir, "data"))
	input, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := input.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}

	out, err := executeSetup(t, input, "--config", filename)
	if err == nil || !strings.Contains(err.Error(), "interactive terminal") || !strings.Contains(err.Error(), "https://nogon.eu/docs/quickstart") {
		t.Fatalf("setup with piped input = %v, want interactive terminal error and quickstart link", err)
	}
	if out != "" {
		t.Errorf("setup prompted with piped input: %q", out)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("setup created files: %v, %v", entries, err)
	}
}

func TestSetupUsesCLIStylesAndRespectsOutputProfile(t *testing.T) {
	for _, tc := range []struct {
		name, force, noColor string
		styled               bool
	}{
		{name: "color enabled", force: "1", styled: true},
		{name: "redirected output"},
		{name: "no color", force: "1", noColor: "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := setupTestHome(t)
			t.Setenv("TERM", "xterm-256color")
			t.Setenv("CLICOLOR", "")
			t.Setenv("CLICOLOR_FORCE", tc.force)
			t.Setenv("NO_COLOR", tc.noColor)
			t.Setenv("TTY_FORCE", "")
			filename := filepath.Join(dir, "setup config.yml")
			out, err := executeSetup(t, strings.NewReader("\n\nyes\nno\n"), "--config", filename)
			if err != nil {
				t.Fatal(err)
			}
			plain := ansi.Strip(out)
			for _, part := range []string{"Config file:", strconv.Quote(filename), "Save this configuration?", "Config file created."} {
				if !strings.Contains(plain, part) {
					t.Errorf("setup omitted %q: %q", part, plain)
				}
				if tc.styled && !regexp.MustCompile(`\x1b\[[0-9;]*m`+regexp.QuoteMeta(part)).MatchString(out) {
					t.Errorf("setup did not style %q in color output", part)
				}
			}
			if !tc.styled && out != plain {
				t.Errorf("plain setup output contained ANSI sequences: %q", out)
			}
		})
	}
}

func TestSetupSavesPrivateSharedConfigurationAndGuidesFirstAdmin(t *testing.T) {
	dir := setupTestHome(t)
	filename := filepath.Join(dir, "settings", "nogon.yml")
	const baseURL = "https://search.example.test/library"
	out, err := executeSetup(t, strings.NewReader("\nshared\n"+baseURL+"\nyes\n"), "--config", filename)
	if err != nil {
		t.Fatal(err)
	}
	beforeStart, _, hasStart := strings.Cut(out, "Run nogon listen --config")
	for _, want := range []string{baseURL, "reverse proxy", "Nogon stopped", "nogon user create --offline --admin", "config path shown above", "After the administrator exists"} {
		if !hasStart || !strings.Contains(beforeStart, want) {
			t.Errorf("setup did not explain %q before starting Nogon: %s", want, out)
		}
	}
	c, _, err := config.LoadForInspection(filename, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if !c.App.UserHandling || c.App.Public || c.Server.ProxyAuthHeader != "" || c.Server.Address != "127.0.0.1:4433" || c.BaseURL("") != baseURL {
		t.Fatalf("setup did not save private shared access at %s with a loopback listener", baseURL)
	}
	if _, err := os.Stat(c.App.Directory); !os.IsNotExist(err) {
		t.Fatalf("setup initialized runtime storage before bootstrap: %v", err)
	}
	saved, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("resume bootstrap", func(t *testing.T) {
		// Probe an offline listener even if Nogon is running on its default port.
		t.Setenv("NOGON_PORT", "")
		t.Setenv("NOGON__SERVER__ADDRESS", "127.0.0.1:0")
		out, err := executeSetup(t, strings.NewReader("1\nno\n"), "--config", filename)
		if err != nil || !strings.Contains(out, "existing administrator account") || !strings.Contains(out, "nogon user create --offline --admin") {
			t.Fatalf("setup did not explain how to resume bootstrap: %v, %s", err, out)
		}
		if raw, err := os.ReadFile(filename); err != nil || string(raw) != string(saved) {
			t.Fatalf("rerunning setup changed the existing config: %v", err)
		}
		if _, err := os.Stat(c.App.Directory); !os.IsNotExist(err) {
			t.Fatalf("rerunning setup initialized runtime storage: %v", err)
		}
	})
}

func TestSetupRequiresValidHTTPSForSharedAccess(t *testing.T) {
	for _, address := range []string{"http://search.example.test/library", "https:///library", "https://user:private-url-secret@search.example.test", "https://search.example.test:65536"} {
		t.Run(address, func(t *testing.T) {
			dir := setupTestHome(t)
			out, err := executeSetup(t, strings.NewReader("\nshared\n"+address+"\n"))
			if err != nil || !strings.Contains(out, "Enter a valid HTTPS URL") || strings.Contains(out, "Save this configuration?") || strings.Contains(out, "private-url-secret") {
				t.Fatalf("setup did not reject the unsafe HTTPS choice: %v, %s", err, out)
			}
			if _, err := os.Stat(filepath.Join(dir, "config.yml")); !os.IsNotExist(err) {
				t.Fatalf("setup saved config despite an invalid URL: %v", err)
			}
		})
	}
}

func TestSetupCanReturnFromSharedAddressPrompt(t *testing.T) {
	dir := setupTestHome(t)
	out, err := executeSetup(t, strings.NewReader("\nshared\n\n\n\nno\n"))
	if err != nil || strings.Count(out, "Access from this computer") != 2 || !strings.Contains(out, "Config file created.") {
		t.Fatalf("Enter did not return to access selection from the shared address prompt: %v\n%s", err, out)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "config.yml")); err != nil || string(raw) != "{}\n" {
		t.Fatalf("setup did not save the personal defaults: %q, %v", raw, err)
	}
}

func TestSetupRejectsConflictingAccessOverrides(t *testing.T) {
	for _, tc := range []struct{ name, variable, value, access string }{
		{"personal nonlocal listen address", "NOGON__SERVER__ADDRESS", "0.0.0.0:4433", "personal\n"},
		{"shared nonlocal listen address", "NOGON__SERVER__ADDRESS", "0.0.0.0:4433", "shared\nhttps://search.example.test\n"},
		{"shared anonymous search", "NOGON__APP__PUBLIC", "true", "shared\nhttps://search.example.test\n"},
		{"shared user handling disabled", "NOGON__APP__USER_HANDLING", "false", "shared\nhttps://search.example.test\n"},
		{"shared proxy authentication override", "NOGON__SERVER__PROXY_AUTH_HEADER", "Untrusted-User", "shared\nhttps://search.example.test\n"},
		{"shared alternate URL", "NOGON__SERVER__BASE_URL", "http://search.example.test", "shared\nhttps://search.example.test\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := setupTestHome(t)
			t.Setenv(tc.variable, tc.value)
			out, err := executeSetup(t, strings.NewReader("\n"+tc.access+"yes\n"))
			if err == nil || !strings.Contains(err.Error(), tc.variable) || strings.Contains(out, "Save this configuration?") {
				t.Fatalf("setup did not identify %s as a conflicting setting: %v, %s", tc.variable, err, out)
			}
			if _, err := os.Stat(filepath.Join(dir, "config.yml")); !os.IsNotExist(err) {
				t.Fatalf("setup wrote an unsafe config: %v", err)
			}
		})
	}
}

func TestSetupChecksExistingServerAccessOnRequest(t *testing.T) {
	dir := setupTestHome(t)
	const baseURL = "http://127.0.0.1:4433/library"
	filename := filepath.Join(dir, "settings", "nogon.yml")
	writeSetupTestFile(t, filename, "server:\n  base_url: "+baseURL+"\n")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	t.Setenv("CLICOLOR_FORCE", "1")
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	var requests int
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Method != http.MethodGet || r.URL.String() != baseURL+"/api/config" || r.Header.Get("X-Access-Token") != "" {
			t.Errorf("unexpected reachability request: %s %s", r.Method, r.URL)
		}
		return setupConfigResponse(`{"authMode":"none"}`), nil
	})
	out, err := executeSetup(t, strings.NewReader("1\n"), "--config", filename)
	if err != nil || requests != 1 {
		t.Fatalf("setup made %d reachability requests, err=%v", requests, err)
	}
	if !regexp.MustCompile(`\x1b\[(?:[0-9]+;)*(?:92|38;5;10)(?:;[0-9]+)*m✓ Nogon server is reachable at the browser URL\.`).MatchString(out) {
		t.Errorf("setup did not mark reachability with a green checkmark: %q", out)
	}
	plain := ansi.Strip(out)
	if strings.Contains(plain, "Check the connection") || strings.Contains(plain, "Run nogon listen") {
		t.Errorf("setup displayed redundant connection or startup instructions: %q", plain)
	}
	if !strings.Contains(plain, "default config search") || !strings.Contains(plain, "nogon listen --config") {
		t.Errorf("setup did not explain how to use the config on the next startup: %q", plain)
	}
	if strings.Contains(plain, "Did the matching URL appear?") || strings.Contains(plain, "Test an embedding service now?") {
		t.Errorf("access check started an unrelated setup step: %q", plain)
	}
	if strings.Count(plain, "Choose a setup step") != 2 {
		t.Errorf("setup did not return to the menu after checking access: %q", plain)
	}
}

func TestSetupChecksAuthenticatedAccessAtSharedBrowserURL(t *testing.T) {
	dir := setupTestHome(t)
	filename := filepath.Join(dir, "config.yml")
	const yaml = "app:\n  user_handling: true\n  access_token: private-setup-token\nserver:\n  base_url: https://search.example.test/library\n"
	writeSetupTestFile(t, filename, yaml)
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	var requests int
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.String() != "https://search.example.test/library/api/config" {
			t.Errorf("connection check targeted %s", r.URL)
		}
		if requests == 1 {
			if r.Header.Get("X-Access-Token") != "" {
				t.Error("reachability check sent credentials")
			}
			return nil, errors.New("test transport failure containing private-setup-token")
		}
		if requests == 2 {
			return setupConfigResponse(`{"authMode":"user","authenticated":false}`), nil
		}
		if r.Header.Get("X-Access-Token") != "private-setup-token" {
			t.Error("confirmed check did not send the configured token")
		}
		return setupConfigResponse(`{"authMode":"user","authenticated":true,"canConfigure":true}`), nil
	})
	out, err := executeSetup(t, strings.NewReader("1\n\nyes\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Cannot read a Nogon response", "Retry", "Nogon server is reachable", "Administrator access verified"} {
		if !strings.Contains(out, want) {
			t.Errorf("setup did not report %q: %s", want, out)
		}
	}
	if requests != 3 || strings.Contains(out, "private-setup-token") {
		t.Errorf("unexpected access check, %d requests: %s", requests, out)
	}
	if raw, err := os.ReadFile(filename); err != nil || string(raw) != yaml {
		t.Fatalf("setup changed the existing config: %v", err)
	}
}

func setupConfigResponse(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
}

func TestSetupExplainsBrowserURLFailures(t *testing.T) {
	for _, tc := range []struct {
		name, path, want string
		status           int
	}{
		{name: "invalid certificate", path: "/library", want: "TLS certificate verification failed"},
		{name: "unexpected redirect", path: "/library", status: http.StatusFound, want: "unexpected redirect (HTTP 302)"},
		{name: "prefix route missing", path: "/library", status: http.StatusNotFound, want: `preserves the "/library" path prefix`},
		{name: "prefix omitted", status: http.StatusNotFound, want: "includes Nogon's path prefix"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := setupTestHome(t)
			baseURL := "https://search.example.test" + tc.path
			writeSetupTestFile(t, filepath.Join(dir, "config.yml"), "server:\n  base_url: "+baseURL+"\n")
			const privateDetail = "private-response-detail"
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != baseURL+"/api/config" || r.Header.Get("X-Access-Token") != "" {
					t.Errorf("unexpected browser URL request: %s %s", r.Method, r.URL.Host)
					return nil, errors.New("unexpected request")
				}
				if tc.status == 0 {
					return nil, &tls.CertificateVerificationError{Err: errors.New(privateDetail)}
				}
				return &http.Response{
					StatusCode: tc.status,
					Body:       io.NopCloser(strings.NewReader(privateDetail)),
					Header:     http.Header{"Location": {"https://other.example.test/?secret=" + privateDetail}},
				}, nil
			})
			out, err := executeSetup(t, strings.NewReader("1\nno\n"))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{tc.want, "nogon doctor"} {
				if !strings.Contains(out, want) {
					t.Errorf("setup did not explain %q: %s", want, out)
				}
			}
			if strings.Contains(out, privateDetail) || strings.Contains(out, "Nogon server is reachable") {
				t.Errorf("setup gave an unsafe or misleading browser URL result: %s", out)
			}
		})
	}
}

func TestSetupChecksSharedListenerAndBrowserURLSeparately(t *testing.T) {
	for _, tc := range []struct {
		name, wantLocal, wantBrowser string
		localStatus, browserStatus   int
		wantStartup                  bool
	}{
		{name: "local listener healthy and proxy misrouted", localStatus: http.StatusOK, browserStatus: http.StatusNotFound, wantLocal: "Local listener is reachable", wantBrowser: "Browser URL check failed"},
		{name: "browser URL healthy despite local failure", localStatus: http.StatusServiceUnavailable, browserStatus: http.StatusOK, wantLocal: "Local listener health check returned HTTP 503", wantBrowser: "Nogon server is reachable"},
		{name: "both checks fail", localStatus: http.StatusServiceUnavailable, browserStatus: http.StatusBadGateway, wantLocal: "Local listener health check returned HTTP 503", wantBrowser: "Browser URL check failed", wantStartup: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := setupTestHome(t)
			const browserURL = "https://search.example.test/library"
			localRequests := make(chan struct{}, 1)
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodHead || r.URL.Path != "/health" || r.Header.Get("X-Access-Token") != "" || r.Header.Get("Authorization") != "" {
					t.Errorf("unexpected local health request: %s %s", r.Method, r.URL)
				}
				select {
				case localRequests <- struct{}{}:
				default:
					t.Error("setup checked the local listener again without prompting")
				}
				w.WriteHeader(tc.localStatus)
			}))
			t.Cleanup(local.Close)
			filename := filepath.Join(dir, "config.yml")
			address := strconv.Quote(strings.TrimPrefix(local.URL, "http://"))
			writeSetupTestFile(t, filename, "app:\n  access_token: private-setup-token\nserver:\n  address: "+address+"\n  base_url: "+browserURL+"\n")
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.String() != browserURL+"/api/config" || r.Header.Get("X-Access-Token") != "" {
					t.Errorf("unexpected browser URL check: %s %s", r.Method, r.URL)
				}
				response := setupConfigResponse(`{"authMode":"none"}`)
				response.StatusCode = tc.browserStatus
				return response, nil
			})
			input := "1\n"
			if tc.browserStatus != http.StatusOK {
				input += "no\n"
			}
			out, err := executeSetup(t, strings.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-localRequests:
			default:
				t.Error("setup did not check the local listener")
			}
			for _, want := range []string{tc.wantLocal, tc.wantBrowser} {
				if !strings.Contains(out, want) {
					t.Errorf("setup did not report %q: %s", want, out)
				}
			}
			if strings.Contains(out, "Run nogon listen") != tc.wantStartup {
				t.Errorf("unexpected startup guidance: %s", out)
			}
		})
	}
}

func TestSetupSeparatesReachabilityFromSignIn(t *testing.T) {
	for _, tc := range []struct {
		name, scheme, input, authMode, wantedOutput string
		status, requests                            int
	}{
		{"rejected token", "https", "yes\nno\nno\n", "user", "The configured access token was rejected.", http.StatusUnauthorized, 2},
		{"browser session with Enter defaults", "https", "\n\n", "user", "Browser sign in confirmed.", 0, 1},
		{"browser sign in without confirmation", "https", "\nyes", "user", "Access verification pending.", 0, 1},
		{"unencrypted connection", "http", "no\n", "user", "Use HTTPS at the browser URL", 0, 1},
		{"wrong server mode", "https", "no\n", "none", "must serve a private instance with individual user accounts", 0, 1},
		{"credential redirect", "https", "yes\nno\nno\n", "user", "Server returned HTTP 302", http.StatusFound, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := setupTestHome(t)
			writeSetupTestFile(t, filepath.Join(dir, "config.yml"), "app:\n  user_handling: true\n  access_token: private-setup-token\nserver:\n  base_url: "+tc.scheme+"://search.example.test/library\n")
			transport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = transport })
			var requests int
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				requests++
				token := r.Header.Get("X-Access-Token")
				if r.URL.Hostname() != "search.example.test" || (requests == 1 && token != "") || (requests == 2 && token != "private-setup-token") {
					t.Errorf("unexpected request to %s with token present %t", r.URL, token != "")
				}
				if requests == 1 {
					return setupConfigResponse(`{"authMode":"` + tc.authMode + `","authenticated":false}`), nil
				}
				return &http.Response{
					StatusCode: tc.status,
					Body:       io.NopCloser(strings.NewReader("private-setup-token")),
					Header:     http.Header{"Location": {"https://other.example.test/"}},
				}, nil
			})
			out, err := executeSetup(t, strings.NewReader("1\n"+tc.input))
			if err != nil || !strings.Contains(out, "Nogon server is reachable") || !strings.Contains(out, tc.wantedOutput) {
				t.Fatalf("unexpected access check: %v, %s", err, out)
			}
			if requests != tc.requests || strings.Contains(out, "private-setup-token") || strings.Contains(out, "Administrator access verified") {
				t.Errorf("unexpected access result after %d requests: %s", requests, out)
			}
			if tc.wantedOutput != "Browser sign in confirmed." && strings.Contains(out, "Browser sign in confirmed.") {
				t.Errorf("setup reported an unconfirmed browser sign in: %s", out)
			}
		})
	}
}

func TestSetupGuidesFirstSearchOnRequest(t *testing.T) {
	for _, tc := range []struct {
		name, input, authMode string
		retry, confirmed      bool
	}{
		{name: "unrelated server"},
		{name: "reachable server only", authMode: "none"},
		{name: "skipped search", authMode: "none", input: "skip\n"},
		{name: "unfinished confirmation", authMode: "none", input: "yes"},
		{name: "search confirmed after retry", authMode: "user", input: "retry\nyes\n", retry: true, confirmed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := setupTestHome(t)
			const baseURL = "http://127.0.0.1:4433/library"
			writeSetupTestFile(t, filepath.Join(dir, "config.yml"), "server:\n  base_url: "+baseURL+"\n")
			transport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = transport })
			var requests int
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				requests++
				if r.Method != http.MethodGet || r.URL.String() != baseURL+"/api/config" {
					t.Errorf("unexpected request during setup: %s %s", r.Method, r.URL)
				}
				return setupConfigResponse(`{"authMode":"` + tc.authMode + `"}`), nil
			})
			out, err := executeSetup(t, strings.NewReader("2\n"+tc.input))
			if err != nil {
				t.Fatal(err)
			}
			if requests != 1 {
				t.Errorf("unexpected number of connection requests: %d", requests)
			}
			if tc.authMode == "" {
				for _, want := range []string{"Response is not a supported Nogon configuration.", "Run nogon listen", "Choose a setup step"} {
					if !strings.Contains(out, want) {
						t.Errorf("setup did not report %q: %s", want, out)
					}
				}
				if strings.Contains(out, "Nogon server is reachable") || strings.Contains(out, "Did the matching URL appear?") {
					t.Errorf("setup accepted a response from an unrelated server: %s", out)
				}
			} else {
				for _, want := range []string{"Nogon server is reachable", "Add a page", baseURL + "/add", "title or text", "matching URL"} {
					if !strings.Contains(out, want) {
						t.Errorf("setup did not explain %q: %s", want, out)
					}
				}
				for _, unwanted := range []string{"Install the browser extension", "Did you verify sign in", "Test an embedding service now?"} {
					if strings.Contains(out, unwanted) {
						t.Errorf("first search started an unrelated step %q: %s", unwanted, out)
					}
				}
			}
			wantPending := tc.authMode != "" && !tc.confirmed
			if strings.Contains(out, "First search confirmed") != tc.confirmed || strings.Contains(out, "First search pending") != wantPending {
				t.Errorf("setup reported the wrong first search status: %s", out)
			}
			if strings.Contains(out, "If the page was skipped") != tc.retry {
				t.Errorf("setup gave unexpected retry guidance: %s", out)
			}
		})
	}
}

func TestSetupGuidesBrowserExtensionOnRequest(t *testing.T) {
	dir := setupTestHome(t)
	const baseURL = "https://search.example.test/library"
	writeSetupTestFile(t, filepath.Join(dir, "config.yml"), "app:\n  user_handling: true\n  access_token: private-setup-token\nserver:\n  base_url: "+baseURL+"\n")
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.String() != baseURL+"/api/config" || r.Header.Get("X-Access-Token") != "" {
			t.Errorf("unexpected browser extension setup request: %s %s", r.Method, r.URL)
		}
		return setupConfigResponse(`{"authMode":"user"}`), nil
	})
	out, err := executeSetup(t, strings.NewReader("9\n3\n\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Enter a number from the menu.", "https://nogon.eu/docs/browser-extension", "set Server URL to " + baseURL, "Authenticate with Browser Session", "personal access token", "Keep Submit as public documents off"} {
		if !strings.Contains(out, want) {
			t.Errorf("browser extension setup omitted %q: %s", want, out)
		}
	}
	privacyNote, afterCapture, found := strings.Cut(out, "Index this page now")
	if !found || !strings.Contains(privacyNote, "content visible while signed in") || !strings.Contains(privacyNote, "Turn off Automatic indexing") {
		t.Errorf("setup did not explain privacy controls before prompting capture: %s", out)
	}
	if !strings.Contains(afterCapture, "Choose a setup step") {
		t.Errorf("setup did not return to the menu after browser extension instructions: %s", out)
	}
	for _, unwanted := range []string{"private-setup-token", "Check the configured access token", "Did you verify sign in", "Did the matching URL appear?", "Test an embedding service now?"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("browser extension setup showed unexpected text %q: %s", unwanted, out)
		}
	}
}

func TestSetupSemanticProbeUsesOnlyConsentedSample(t *testing.T) {
	for _, tc := range []struct {
		name, inputs, outcome, response string
		status                          int
		request, keyPrompt              bool
	}{
		{name: "skipped step", inputs: "\n", outcome: "Semantic search is disabled"},
		{name: "declined request with Enter defaults", inputs: "\n\n", outcome: "Embedding probe skipped"},
		{name: "declined with API key", inputs: "yes\nno\n", outcome: "Embedding probe skipped", keyPrompt: true},
		{name: "matched dimensions", inputs: "yes\nyes\n", outcome: "Embedding probe passed with 3 dimensions", response: `{"data":[{"embedding":[1,2,3]}]}`, status: http.StatusOK, request: true, keyPrompt: true},
		{name: "wrong dimensions", inputs: "yes\nyes\n", outcome: "expected 3, got 2", response: `{"data":[{"embedding":[1,2]}]}`, status: http.StatusOK, request: true, keyPrompt: true},
		{name: "unauthorized", inputs: "yes\nyes\n", outcome: "Embedding service rejected authentication", response: "private-probe-key", status: http.StatusUnauthorized, request: true, keyPrompt: true},
		{name: "timeout", inputs: "yes\nyes\n", outcome: "Embedding probe timed out", request: true, keyPrompt: true},
		{name: "redirect", inputs: "yes\nyes\n", outcome: "HTTP 307", response: "private-probe-key", status: http.StatusTemporaryRedirect, request: true, keyPrompt: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := setupTestHome(t)
			const endpoint = "https://embeddings.example.test/v1/embeddings"
			const original = "semantic_search:\n  embedding_model: previous-model\n"
			filename := filepath.Join(dir, "config.yml")
			writeSetupTestFile(t, filename, original)
			transport, passwordPrompt := http.DefaultTransport, promptPassword
			t.Cleanup(func() { http.DefaultTransport, promptPassword = transport, passwordPrompt })
			var requested, prompted bool
			promptPassword = func(string) (string, error) {
				prompted = true
				return "private-probe-key", nil
			}
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodPost || r.URL.String() != endpoint || !tc.request {
					t.Errorf("unexpected request during semantic search setup: %s %s", r.Method, r.URL)
					return nil, errors.New("unexpected request")
				}
				requested = true
				if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > 10*time.Second {
					t.Error("embedding probe did not impose a short deadline")
				}
				if r.Header.Get("Authorization") != "Bearer private-probe-key" {
					t.Error("probe did not use the explicitly entered credential")
				}
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(payload, map[string]any{"input": "Nogon embedding connection test.", "model": "probe-model", "dimensions": float64(3)}) {
					t.Errorf("unexpected probe payload: %v", payload)
				}
				if tc.status == 0 {
					return nil, context.DeadlineExceeded
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.response)), Header: http.Header{"Location": {"https://other.example.test/"}}}, nil
			})

			input := "4\n"
			if tc.name != "skipped step" {
				input += "yes\n" + endpoint + "\nprobe-model\n3\n"
			}
			out, err := executeSetup(t, strings.NewReader(input+tc.inputs))
			if err != nil || requested != tc.request || prompted != tc.keyPrompt || !strings.Contains(out, tc.outcome) || strings.Contains(out, "private-probe-key") {
				t.Fatalf("unexpected probe result, requested %t, key prompted %t: %v\n%s", requested, prompted, err, out)
			}
			if strings.Contains(out, "Did the matching URL appear?") || strings.Contains(out, "Did you verify sign in") {
				t.Errorf("semantic search required an unrelated setup step: %s", out)
			}
			if tc.name == "matched dimensions" {
				for _, want := range []string{"Instance settings", "Save and apply", "semantic_search.embedding_model", "main configuration", "nogon reindex", "Use semantic search"} {
					if !strings.Contains(out, want) {
						t.Errorf("successful probe omitted %q: %s", want, out)
					}
				}
			}
			if raw, err := os.ReadFile(filename); err != nil || string(raw) != original {
				t.Fatalf("probe changed configuration: %v", err)
			}
		})
	}
}

func TestSetupSemanticProbeKeepsSavedCredentialsAtTheirEndpoint(t *testing.T) {
	for _, sameEndpoint := range []bool{false, true} {
		name := "different endpoint"
		if sameEndpoint {
			name = "same endpoint"
		}
		t.Run(name, func(t *testing.T) {
			dir := setupTestHome(t)
			const savedEndpoint = "https://embeddings.example.test/v1/embeddings?api-version=private-query-value"
			const newEndpoint = "https://other.example.test/v1/embeddings"
			writeSetupTestFile(t, filepath.Join(dir, "config.yml"), "semantic_search:\n  enable: true\n  embedding_endpoint: "+savedEndpoint+"\n  dimensions: 3\n  api_key: private-saved-key\n  headers:\n    X-Embedding-Auth: private-header-value\n")
			t.Setenv("NOGON__SEMANTIC_SEARCH__EMBEDDING_MODEL", "saved-model")
			transport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = transport })
			endpoint, input := newEndpoint, newEndpoint+"\n\n\nno\nyes\n"
			if sameEndpoint {
				endpoint, input = savedEndpoint, "\n\n\nyes\nyes\n"
			}
			var requested bool
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodPost || r.URL.String() != endpoint {
					t.Error("probe targeted an unexpected endpoint")
					return nil, errors.New("unexpected request")
				}
				requested = true
				wantKey, wantHeader := "", ""
				if sameEndpoint {
					wantKey, wantHeader = "Bearer private-saved-key", "private-header-value"
				}
				if r.Header.Get("Authorization") != wantKey || r.Header.Get("X-Embedding-Auth") != wantHeader {
					t.Error("probe used the wrong credentials for the selected endpoint")
				}
				return setupConfigResponse(`{"data":[{"embedding":[1,2,3]}]}`), nil
			})
			out, err := executeSetup(t, strings.NewReader("4\nyes\n"+input))
			if err != nil || !requested {
				t.Fatalf("setup did not test the selected endpoint: %v", err)
			}
			for _, want := range []string{"Semantic search is enabled", "query parameters hidden", "NOGON__SEMANTIC_SEARCH__EMBEDDING_MODEL", "Embedding probe passed"} {
				if !strings.Contains(out, want) {
					t.Errorf("setup did not show %q", want)
				}
			}
			for _, secret := range []string{"private-query-value", "private-saved-key", "private-header-value"} {
				if strings.Contains(out, secret) {
					t.Error("setup disclosed an embedding credential")
				}
			}
		})
	}
}

func TestSetupSavesReviewedStorageChoice(t *testing.T) {
	dir := setupTestHome(t)
	filename := filepath.Join(dir, "settings", "nogon.yml")
	data := filepath.Join(dir, "Search data")
	out, err := executeSetup(t, strings.NewReader(data+"\n\nyes\n"), "--config", filename)
	if err != nil {
		t.Fatal(err)
	}
	review, _, prompted := strings.Cut(out, "Save this configuration?")
	for _, detail := range []string{"nogon.yml", "Search data", "SQLite", "http://127.0.0.1:4433", "Watched folders", "CLI file imports"} {
		if !prompted || !strings.Contains(review, detail) {
			t.Errorf("setup did not explain %q before asking to save: %s", detail, out)
		}
	}
	if !strings.Contains(out, "Config file created") || !strings.Contains(out, "default config search") || !strings.Contains(out, "nogon listen --config") {
		t.Errorf("setup did not report how to use the new config: %s", out)
	}
	raw, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]any
	if err := yaml.Unmarshal(raw, &values); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"app": map[string]any{"directory": data}}
	if !reflect.DeepEqual(values, want) {
		t.Errorf("saved configuration = %v, want only the selected storage setting %v", values, want)
	}
	c, _, err := config.LoadForInspection(filename, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("saved configuration is invalid: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "settings" {
		t.Fatalf("setup created unexpected files: %v, %v", entries, err)
	}
	entries, err = os.ReadDir(filepath.Dir(filename))
	if err != nil || len(entries) != 1 || entries[0].Name() != "nogon.yml" {
		t.Fatalf("setup created unexpected files next to config: %v, %v", entries, err)
	}
}

func TestSetupStartupWithDiscoveredConfigAndCustomStorage(t *testing.T) {
	for _, scenario := range []string{"working directory", "user config directory", "environment selects a different file"} {
		t.Run(scenario, func(t *testing.T) {
			dir := setupTestHome(t)
			filename := filepath.Join(dir, "config.yml")
			if scenario == "user config directory" {
				filename = filepath.Join(dir, "nogon", "config.yml")
			}
			overridden := scenario == "environment selects a different file"
			if overridden {
				other := filepath.Join(dir, "other.yml")
				writeSetupTestFile(t, other, "{}\n")
				t.Setenv("NOGON_CONFIG", other)
			}
			data := filepath.Join(dir, "Search data")
			out, err := executeSetup(t, strings.NewReader(data+"\n\nyes\n"), "--config", filename)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "nogon listen") || !strings.Contains(out, "loads the selected data directory from this config") {
				t.Errorf("setup did not explain startup with the discovered config: %s", out)
			}
			want := "Run nogon listen --config '" + filename + "'"
			if !strings.Contains(out, want+"\n") {
				t.Errorf("setup did not print the complete startup command %q: %s", want, out)
			}
		})
	}
}

func TestSetupQuotesConfigPathInStartupCommand(t *testing.T) {
	dir := setupTestHome(t)
	filename := filepath.Join(dir, "my config's $data.yml")
	out, err := executeSetup(t, strings.NewReader("\n\nyes\n"), "--config", filename)
	if err != nil {
		t.Fatal(err)
	}
	quotedName := `my config'"'"'s $data.yml`
	if runtime.GOOS == "windows" {
		quotedName = "my config''s $data.yml"
	}
	want := "Run nogon listen --config '" + filepath.Join(dir, quotedName) + "'"
	if !strings.Contains(out, want+"\n") {
		t.Errorf("setup did not quote the startup command %q: %s", want, out)
	}
}

func TestSetupAcceptsDefaultAndRestartsWithoutWriting(t *testing.T) {
	dir := setupTestHome(t)
	filename := filepath.Join(dir, "config.yml")
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	var requests int
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Method != http.MethodGet || r.URL.String() != "http://127.0.0.1:4433/api/config" || r.Header.Get("X-Access-Token") != "" {
			t.Errorf("unexpected request during setup: %s %s", r.Method, r.URL)
		}
		return setupConfigResponse(`{"authMode":"none"}`), nil
	})
	out, err := executeSetup(t, strings.NewReader(strings.Repeat("\n", 6)))
	if err != nil || requests != 1 {
		t.Fatalf("setup with defaults made %d requests: %v\n%s", requests, err, out)
	}
	for _, want := range []string{"Save this configuration? [Y/n]", "Config file created.", "Nogon server is reachable at the browser URL.", "Did the matching URL appear? [YES/retry/skip]", "First search confirmed.", "Test an embedding service now? [y/N]"} {
		if !strings.Contains(out, want) {
			t.Errorf("setup with defaults did not report %q: %s", want, out)
		}
	}
	if strings.Contains(out, "Choose a setup step") {
		t.Errorf("setup interrupted the first launch walkthrough with the menu: %s", out)
	}
	if raw, err := os.ReadFile(filename); err != nil || string(raw) != "{}\n" {
		t.Fatalf("config with defaults = %q, %v", raw, err)
	}
	t.Run("rerun", func(t *testing.T) {
		out, err := executeSetup(t, strings.NewReader("\n"))
		if err != nil || !strings.Contains(out, "Using the existing installation") || !strings.Contains(out, "Choose a setup step") || strings.Contains(out, "Save this configuration?") {
			t.Fatalf("rerun = %v, output = %q", err, out)
		}
		if requests != 1 {
			t.Errorf("rerun contacted the server without a menu selection: %d total requests", requests)
		}
		if raw, err := os.ReadFile(filename); err != nil || string(raw) != "{}\n" {
			t.Fatalf("rerun changed existing config: %q, %v", raw, err)
		}
	})
}

func TestSetupCancellationDoesNotCreateFiles(t *testing.T) {
	for _, input := range []string{"", "\n", "\n\n", "\n\nno\n", "\n\nyes", "\nshared\n"} {
		t.Run(input, func(t *testing.T) {
			dir := setupTestHome(t)
			out, err := executeSetup(t, strings.NewReader(input), "--config", filepath.Join(dir, "nested", "config.yml"))
			if err != nil || !strings.Contains(out, "Setup canceled") {
				t.Fatalf("setup with %q = %v, output = %q", input, err, out)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatalf("canceled setup created files: %v, %v", entries, err)
			}
		})
	}
}

func TestSetupPreservesDiscoveredInstallations(t *testing.T) {
	for _, scenario := range []string{"web settings only", "legacy config"} {
		t.Run(scenario, func(t *testing.T) {
			dir := setupTestHome(t)
			data := filepath.Join(setupTestDataRoot(dir), "hister")
			managed := filepath.Join(data, "config.web.yml")
			files := map[string]string{
				managed: "server:\n  base_url: https://search.example.test/library\n",
			}
			wantConfig := "(defaults)"
			if scenario == "legacy config" {
				legacy := filepath.Join(dir, ".histerrc")
				files[legacy] = "app:\n  access_token: secret-token\nserver:\n  database: host=localhost password=secret-db-password\n"
				wantConfig = ".histerrc"
			}
			for filename, content := range files {
				writeSetupTestFile(t, filename, content)
			}
			out, err := executeSetup(t, strings.NewReader(""))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{wantConfig, "hister", "https://search.example.test/library", "Using the existing installation"} {
				if !strings.Contains(out, want) {
					t.Errorf("setup did not show %q: %s", want, out)
				}
			}
			if strings.Contains(out, "Save this configuration?") || strings.Contains(out, "secret-") || (scenario == "legacy config" && !strings.Contains(out, "PostgreSQL")) {
				t.Errorf("unexpected output for existing configuration: %s", out)
			}
			for filename, content := range files {
				if raw, err := os.ReadFile(filename); err != nil || string(raw) != content {
					t.Errorf("setup modified %s: %q, %v", filename, raw, err)
				}
			}
			if entries, err := os.ReadDir(data); err != nil || len(entries) != 1 || entries[0].Name() != "config.web.yml" {
				t.Errorf("setup created runtime files: %v, %v", entries, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "config.yml")); !os.IsNotExist(err) {
				t.Errorf("setup wrote a new main configuration: %v", err)
			}
		})
	}
}

func TestSetupPreservesAnExistingDatabaseOutsideTheDataDirectory(t *testing.T) {
	dir := setupTestHome(t)
	database := filepath.Join(dir, "instance.sqlite3")
	writeSetupTestFile(t, database, "existing database")
	t.Setenv("NOGON__SERVER__DATABASE", database)
	filename := filepath.Join(dir, "config.yml")
	out, err := executeSetup(t, strings.NewReader(""))
	if err != nil || !strings.Contains(out, "Using the existing installation") || strings.Contains(out, "Save this configuration?") {
		t.Fatalf("setup = %v, output = %q, want existing installation", err, out)
	}
	if _, err := os.Stat(filename); !os.IsNotExist(err) {
		t.Errorf("setup wrote a new main configuration: %v", err)
	}
}

func TestSetupReportsStorageFromOverridingEnvironment(t *testing.T) {
	dir := setupTestHome(t)
	t.Setenv("HISTER_DATA_DIR", filepath.Join(dir, "legacy-location"))
	t.Setenv("NOGON_DATA_DIR", filepath.Join(dir, "selected-location"))
	out, err := executeSetup(t, strings.NewReader("\nyes\n"))
	if err != nil || !strings.Contains(out, "NOGON_DATA_DIR") || !strings.Contains(out, "selected-location") || strings.Contains(out, "legacy-location") {
		t.Fatalf("setup = %v, output = %q, want Nogon environment override", err, out)
	}
	if !strings.Contains(out, "Keep NOGON_DATA_DIR set when starting Nogon") {
		t.Errorf("setup did not explain how to retain the selected storage at startup: %s", out)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "config.yml")); err != nil || string(raw) != "{}\n" {
		t.Fatalf("setup persisted an environment override: %q, %v", raw, err)
	}
}

func TestSetupReportsInvalidConfigurationAndStorage(t *testing.T) {
	for _, scenario := range []string{"invalid config", "inaccessible storage", "selected storage is a file", "ambiguous storage"} {
		t.Run(scenario, func(t *testing.T) {
			dir := setupTestHome(t)
			want := "app.directory"
			input := "\nyes\n"
			switch scenario {
			case "invalid config":
				writeSetupTestFile(t, filepath.Join(dir, ".histerrc"), "server: [")
				want = "invalid configuration YAML"
			case "inaccessible storage", "selected storage is a file":
				data := filepath.Join(dir, "data-file")
				writeSetupTestFile(t, data, "not a directory")
				want = "app.directory " + strconv.Quote(data) + " is not a directory"
				if scenario == "inaccessible storage" {
					t.Setenv("NOGON_DATA_DIR", data)
				} else {
					input = data + "\n\nyes\n"
				}
			case "ambiguous storage":
				for _, name := range []string{"nogon", "hister"} {
					writeSetupTestFile(t, filepath.Join(setupTestDataRoot(dir), name, "rules.json"), "{}")
				}
			}
			out, err := executeSetup(t, strings.NewReader(input))
			if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(out, "Save this configuration?") {
				t.Fatalf("setup = %v, output = %q, want %q error before save", err, out, want)
			}
			if _, err := os.Stat(filepath.Join(dir, "config.yml")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("setup created a configuration file: %v", err)
			}
			if scenario == "invalid config" && !strings.Contains(err.Error(), ".histerrc") {
				t.Errorf("setup did not identify the invalid file: %v", err)
			}
		})
	}
}

func TestSetupPreservesConfigCreatedDuringReview(t *testing.T) {
	for _, filename := range []string{"config.yml", ".histerrc"} {
		t.Run(filename, func(t *testing.T) {
			dir := setupTestHome(t)
			const original = "app:\n  title: Configuration from another terminal\n"
			confirm := strings.NewReader("yes\n")
			input := io.MultiReader(strings.NewReader("\n\n"), setupTestReader(func(p []byte) (int, error) {
				writeSetupTestFile(t, filepath.Join(dir, filename), original)
				return confirm.Read(p)
			}))
			out, err := executeSetup(t, input)
			if err == nil || !strings.Contains(err.Error(), "already exists") || strings.Contains(out, "Config file created") {
				t.Errorf("setup reported success after another config appeared: %v, output = %q", err, out)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != filename {
				t.Errorf("setup created files during concurrent config creation: %v, %v", entries, err)
			}
			if raw, err := os.ReadFile(filepath.Join(dir, filename)); err != nil || string(raw) != original {
				t.Errorf("setup changed existing config: %q, %v", raw, err)
			}
		})
	}
}

type setupTestReader func([]byte) (int, error)

func (r setupTestReader) Read(p []byte) (int, error) { return r(p) }

func setupTestDataRoot(dir string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(dir, "Library", "Application Support")
	}
	return dir
}

func writeSetupTestFile(t *testing.T, filename, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func setupTestHome(t *testing.T) string {
	t.Helper()
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("setup test server is offline")
	})
	dir := t.TempDir()
	t.Chdir(dir)
	for _, key := range []string{"NOGON_CONFIG", "HISTER_CONFIG", "NOGON_DATA_DIR", "HISTER_DATA_DIR", "NOGON__APP__DIRECTORY", "HISTER__APP__DIRECTORY"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "LOCALAPPDATA", "APPDATA"} {
		t.Setenv(key, dir)
	}
	return dir
}

func executeSetup(t *testing.T, input io.Reader, args ...string) (string, error) {
	t.Helper()
	rootCmd.SetIn(input)
	t.Cleanup(func() { rootCmd.SetIn(nil) })
	return executeInspection(t, append([]string{"setup"}, args...)...)
}
