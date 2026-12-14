// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"github.com/asciimoo/nogon/server/document"
	"github.com/asciimoo/nogon/server/testutil"
)

func TestSearchOrigin(t *testing.T) {
	cfg := testutil.InitModel(t)
	if err := cfg.SaveRules(); err != nil {
		t.Fatal(err)
	}
	idx := newServerTestIndexer(t, cfg)
	const marker = "https://example.test/fixture"
	if err := idx.Add(&document.Document{URL: marker, Title: "Notebook", Text: "Notebook", Processed: true}); err != nil {
		t.Fatal(err)
	}
	handler := registerEndpoints(cfg, idx)
	const foreign = "https://other.example"
	for _, tc := range []struct {
		name    string
		origins []string
		allowed bool
	}{
		{"native", nil, true},
		{"configured", []string{cfg.Server.BaseURL}, true},
		{"localhost", []string{"http://localhost:4433"}, true},
		{"CLI", []string{"nogon://"}, true},
		{"legacy CLI", []string{"hister://"}, true},
		{"foreign", []string{foreign}, false},
		{"different scheme", []string{"https://127.0.0.1:4433"}, false},
		{"different port", []string{"http://localhost:4434"}, false},
		{"null", []string{"null"}, false},
		{"extension outside API", []string{chromeExtensionOrigin}, false},
		{"empty", []string{""}, false},
		{"credentials", []string{"http://user@localhost:4433"}, false},
		{"path", []string{"http://localhost:4433/path"}, false},
		{"custom scheme", []string{"nogon://other.example"}, false},
		{"two origins", []string{cfg.Server.BaseURL + " " + foreign}, false},
		{"duplicate", []string{cfg.Server.BaseURL, foreign}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, format := range []string{"parameter", "header"} {
				req := testutil.NewRequest(http.MethodGet, "/search?q=notebook", nil)
				if format == "parameter" {
					req.URL.RawQuery += "&format=json"
				} else {
					req.Header.Set("Accept", "application/json")
				}
				for _, origin := range tc.origins {
					req.Header.Add("Origin", origin)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				want := http.StatusForbidden
				if tc.allowed {
					want = http.StatusOK
				}
				if rec.Code != want || strings.Contains(rec.Body.String(), marker) != tc.allowed {
					t.Errorf("%s returned %d, want %d with result present %t", format, rec.Code, want, tc.allowed)
				}
			}
		})
	}
	for _, path := range []string{"/search?q=notebook", "/search?q=notebook&format=json", "/basic?q=notebook", "/api/facets?q=notebook", "/suggest?q=notebook"} {
		for _, headers := range []map[string]string{{"Origin": foreign}, {"Host": "other.example:4433"}} {
			rec := testutil.ServeHTTP(t, handler, http.MethodGet, path, nil, headers)
			if rec.Code != http.StatusForbidden || rec.Body.Len() != 0 {
				t.Errorf("%s with %v returned %d with %d bytes", path, headers, rec.Code, rec.Body.Len())
			}
		}
	}
}

func TestSearchOriginWithAuthentication(t *testing.T) {
	cfg, handler := newTokenTestServer(t, false)
	cookie := tokenLoginCookie(t, handler, nil)
	for _, credentials := range []map[string]string{
		{"Authorization": "Bearer " + cfg.App.AccessToken},
		{"Cookie": cookie.Name + "=" + cookie.Value},
	} {
		for _, origin := range []string{cfg.Server.BaseURL, "https://other.example"} {
			credentials["Origin"] = origin
			rec := testutil.ServeHTTP(t, handler, http.MethodGet, "/search?q=notebook&format=json", nil, credentials)
			want := http.StatusForbidden
			if origin == cfg.Server.BaseURL {
				want = http.StatusOK
			}
			if rec.Code != want {
				t.Errorf("origin %q returned %d, want %d", origin, rec.Code, want)
			}
		}
	}
}

func TestServerHost(t *testing.T) {
	cfg, _ := newPublicTokenTestServer(t)
	for _, tc := range []struct {
		baseURL, host string
		allowed       bool
	}{
		{"http://127.0.0.1:4433", "localhost:4433", true},
		{"http://localhost:4433", "127.0.0.1:4433", true},
		{"http://[::1]:4433", "[::1]:4433", true},
		{"https://notes.example:443/nogon", "NOTES.example", true},
		{"https://notes.example/nogon", "notes.example:443", true},
		{"http://127.0.0.1:4433", "untrusted.example:4433", false},
		{"http://127.0.0.1:4433", "localhost:4434", true},
		{"http://127.0.0.1:4433", "localhost.example:4433", false},
		{"http://127.0.0.1:4433", "", false},
		{"http://127.0.0.1:4433", "localhost:invalid", false},
		{"http://127.0.0.1:4433", "localhost:4433/other", false},
		{"https://bücher.example", "xn--bcher-kva.example:8080", true},
		{"https://notes.example/nogon", "localhost:4433", false},
		{"https://notes.example/nogon", "notes.example:80", true},
	} {
		t.Run(tc.baseURL+"/"+tc.host, func(t *testing.T) {
			if err := cfg.UpdateBaseURL(tc.baseURL); err != nil {
				t.Fatal(err)
			}
			handler := registerEndpoints(cfg, nil)
			headers := map[string]string{"Host": tc.host, "X-Forwarded-Host": cfg.Host()}
			// A missing query reaches the JSON handler only for a valid host.
			rec := testutil.ServeHTTP(t, handler, http.MethodGet, cfg.BaseURL("/search?format=json"), nil, headers)
			want := http.StatusForbidden
			if tc.allowed {
				want = http.StatusBadRequest
			}
			if rec.Code != want {
				t.Errorf("status = %d, want %d", rec.Code, want)
			}
			if !tc.allowed {
				for _, path := range []string{"/basic", "/api/config", "/api/document", "/mcp"} {
					rec := testutil.ServeHTTP(t, handler, http.MethodGet, cfg.BaseURL(path), nil, headers)
					if rec.Code != http.StatusForbidden {
						t.Errorf("%s returned %d for an unknown host", path, rec.Code)
					}
				}
			}
		})
	}
}

func TestSearchWebSocketOrigin(t *testing.T) {
	cfg, _ := newPublicTokenTestServer(t)
	if err := cfg.UpdateBaseURL("https://notes.example:443/nogon"); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(registerEndpoints(cfg, nil))
	defer s.Close()
	for _, tc := range []struct {
		name, host, origin string
		allowed            bool
	}{
		{"browser", "notes.example", "https://notes.example", true},
		{"terminal", cfg.Host(), cfg.Server.BaseURL, true},
		{"missing origin", cfg.Host(), "", false},
		{"foreign origin", cfg.Host(), "https://other.example", false},
		{"proxy rewrites host", "backend:4433", "https://notes.example", true},
		{"untrusted destination and origin", "other.example", "https://other.example", false},
		{"wrong port", cfg.Host(), "https://notes.example:8443", false},
		{"terminal omits default port", cfg.Host(), "https://notes.example/nogon", true},
		{"wrong prefix", cfg.Host(), "https://notes.example/other", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Even a valid token cannot replace the WebSocket origin check.
			headers := http.Header{"Host": {tc.host}, "Authorization": {"Bearer secret"}}
			if tc.origin != "" {
				headers.Set("Origin", tc.origin)
			}
			conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(s.URL, "http")+"/nogon/search", headers)
			if conn != nil {
				defer func() { _ = conn.Close() }()
			}
			if resp != nil {
				defer func() { _ = resp.Body.Close() }()
			}
			if tc.allowed {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
				t.Fatalf("want a rejected handshake, got response %v, error %v", resp, err)
			}
		})
	}
}

func TestSearchProxyAndNativeClients(t *testing.T) {
	cfg, handler := newPublicTokenTestServer(t)
	cookie := tokenLoginCookie(t, handler, nil)
	const target = "/search?q=notebook&format=json"
	for _, tc := range []struct {
		name    string
		headers map[string]string
		allowed bool
	}{
		{"anonymous", nil, false},
		{"session", map[string]string{"Cookie": cookie.String()}, false},
		{"trusted browser origin", map[string]string{"Origin": cfg.Server.BaseURL}, true},
		{"matching untrusted origin", map[string]string{"Origin": "http://backend:8080"}, false},
		{"incorrect token", map[string]string{"Authorization": "Bearer invalid"}, false},
		{"bearer", map[string]string{"Authorization": "Bearer secret"}, true},
		{"Node fetch", map[string]string{"Sec-Fetch-Mode": "cors", "Authorization": "Bearer secret"}, true},
		{"access token", map[string]string{"X-Access-Token": "secret"}, true},
		{"CLI", map[string]string{"Origin": "nogon://", "X-Access-Token": "secret"}, true},
		{"legacy CLI", map[string]string{"Origin": "hister://", "Authorization": "Bearer secret"}, true},
		{"CLI without credentials", map[string]string{"Origin": "hister://"}, false},
		{"foreign origin", map[string]string{"Origin": "https://other.example", "Authorization": "Bearer secret"}, false},
		{"null origin", map[string]string{"Origin": "null", "Authorization": "Bearer secret"}, false},
		{"cookie with token", map[string]string{"Cookie": cookie.String(), "Authorization": "Bearer secret"}, false},
		{"browser metadata", map[string]string{"Sec-Fetch-Site": "same-origin", "Authorization": "Bearer secret"}, false},
		{"referrer", map[string]string{"Referer": "https://other.example/", "Authorization": "Bearer secret"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := testutil.NewRequest(http.MethodGet, target, nil)
			req.Host = "backend:8080"
			for name, value := range tc.headers {
				req.Header.Set(name, value)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			want := http.StatusForbidden
			if tc.allowed {
				want = http.StatusOK
			}
			if rec.Code != want {
				t.Fatalf("status = %d, want %d", rec.Code, want)
			}
		})
	}
}

func TestNativeTokenOnAlternateHost(t *testing.T) {
	cfg, handler, _, user := newUserDeletionTestServer(t)
	headers := map[string]string{"Host": "backend:4433", "X-Access-Token": user.Token}
	rec := testutil.ServeHTTP(t, handler, http.MethodGet, "/api/profile", nil, headers)
	var profile struct {
		Username string `json:"username"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &profile) != nil || profile.Username != user.Username {
		t.Fatalf("user token did not identify its owner, status %d", rec.Code)
	}
	headers["X-Access-Token"] = "invalid"
	rec = testutil.ServeHTTP(t, handler, http.MethodGet, "/api/config", nil, headers)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("invalid user token returned %d", rec.Code)
	}
	cfg.App.UserHandling = false
	rec = testutil.ServeHTTP(t, registerEndpoints(cfg, nil), http.MethodGet, "/api/config", nil, headers)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unconfigured token returned %d", rec.Code)
	}
}

func TestTerminalOriginWithLoopbackAlias(t *testing.T) {
	cfg := testutil.Config(t)
	if err := cfg.UpdateBaseURL("http://127.0.0.1:4433/notes"); err != nil {
		t.Fatal(err)
	}
	req := testutil.NewRequest(http.MethodGet, "/notes/search", nil)
	req.Header.Set("Origin", "http://localhost:4433/notes")
	if validSearchOrigin(cfg, req, true) {
		t.Fatal("ordinary HTTP origin included a path")
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	if !validSearchOrigin(cfg, req, false) {
		t.Fatal("terminal client could not use the configured prefix on localhost")
	}
}
