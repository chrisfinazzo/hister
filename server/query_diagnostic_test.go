package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/server/document"
	"github.com/asciimoo/nogon/server/indexer"
	"github.com/asciimoo/nogon/server/model"
	"github.com/asciimoo/nogon/server/testutil"

	"github.com/gorilla/websocket"
)

func TestSearchSuggestsFieldCorrectionWithoutChangingMatches(t *testing.T) {
	_, handler, idx, _ := newUserDeletionTestServer(t)
	for _, doc := range []*document.Document{
		{URL: "https://a.test/", Domain: "a.test", Title: "domian:granite", Processed: true},
		{URL: "https://granite/", Domain: "granite", Title: "Field match", Processed: true},
	} {
		if err := idx.Add(doc); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ input, suggestion, domain string }{
		{"domian:granite", "domain:granite", "a.test"},
		{"domain:granite", "", "granite"},
	} {
		rec := testutil.ServeHTTP(t, handler, http.MethodGet, "/search?format=json&q="+url.QueryEscape(tc.input), nil, nil)
		var res indexer.Results
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &res) != nil {
			t.Fatalf("search status %d: %s", rec.Code, rec.Body)
		}
		if res.Query == nil || res.Query.Text != tc.input || len(res.Documents) != 1 || res.Documents[0].Domain != tc.domain {
			t.Fatalf("search for %q changed the query or matches: %s", tc.input, rec.Body)
		}
		if res.QuerySuggestion != tc.suggestion {
			t.Errorf("suggestion for %q = %q, want %q", tc.input, res.QuerySuggestion, tc.suggestion)
		}
	}
}

func TestFieldSuggestionsPreservePersonalAliasesAndHistory(t *testing.T) {
	_, handler, _, user := newUserDeletionTestServer(t)
	if err := model.SaveUserRules(user.ID, &config.Rules{Aliases: config.Aliases{
		"work": "label:internal", "titel:mine": "label:saved",
	}}); err != nil {
		t.Fatal(err)
	}
	if err := model.UpdateHistory(user.ID, "work domian:example.org notes", "https://example.org/", "Notes"); err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Authorization": "Bearer " + user.Token}
	for input, want := range map[string]string{
		"work domian:example.org": "work domain:example.org",
		"work":                    "work domian:example.org notes",
		"titel:mine":              "",
	} {
		rec := testutil.ServeHTTP(t, handler, http.MethodGet, "/search?format=json&q="+url.QueryEscape(input), nil, headers)
		var res indexer.Results
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &res) != nil {
			t.Fatalf("search status %d: %s", rec.Code, rec.Body)
		}
		if res.QuerySuggestion != want {
			t.Errorf("suggestion for %q = %q, want %q", input, res.QuerySuggestion, want)
		}
	}
}

func TestInvalidQueryHTTPResponses(t *testing.T) {
	cfg, handler := newPublicTokenTestServer(t)
	session := newMCPTestSession(t, cfg, handler, "secret")
	headers := map[string]string{"Content-Type": "application/json", "X-Access-Token": "secret", "Origin": "nogon://"}
	for _, input := range []string{"needle OR", `"needle`, "title:", "url_re:[", "needle -type:pdf", "visits:9..2"} {
		t.Run(input, func(t *testing.T) {
			rec := testutil.ServeHTTP(t, handler, http.MethodGet, "/search?q="+url.QueryEscape(input), nil, headers)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "at character") {
				t.Errorf("search status %d: %s", rec.Code, rec.Body)
			}
			rec = testutil.ServeHTTP(t, handler, http.MethodGet, "/api/facets?q="+url.QueryEscape(input), nil, headers)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "at character") {
				t.Errorf("facets status %d: %s", rec.Code, rec.Body)
			}
			for _, path := range []string{"/api/delete", "/api/update"} {
				for _, dryRun := range []bool{true, false} {
					body, err := json.Marshal(map[string]any{"query": input, "dry_run": dryRun, "changes": map[string]string{"label": "changed"}})
					if err != nil {
						t.Fatal(err)
					}
					rec := testutil.ServeHTTP(t, handler, http.MethodPost, path, strings.NewReader(string(body)), headers)
					if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "at character") {
						t.Errorf("%s dry_run=%v status %d: %s", path, dryRun, rec.Code, rec.Body)
					}
				}
			}
			args, err := json.Marshal(map[string]string{"query": input})
			if err != nil {
				t.Fatal(err)
			}
			if text := mcpTestToolError(t, session, "search", args); !strings.Contains(text, "at character") {
				t.Errorf("MCP diagnostic: %s", text)
			}
		})
	}
}

func TestInvalidQueryDoesNotRedirectAwayFromDiagnostics(t *testing.T) {
	cfg, handler := newPublicTokenTestServer(t)
	cfg.App.RedirectOnNoResults = true
	previousFiles := staticTextFiles
	staticTextFiles = make(map[string][]byte)
	t.Cleanup(func() { staticTextFiles = previousFiles })
	if err := parseStaticFiles(""); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"needle OR", `"needle`, "url_re:[", "added:>2026-02-29"} {
		rec := testutil.ServeHTTP(t, handler, http.MethodGet, "/?q="+url.QueryEscape(input), nil, nil)
		if rec.Code != http.StatusOK || rec.Header().Get("Location") != "" {
			t.Errorf("query %q redirected away from the app: status %d, location %q", input, rec.Code, rec.Header().Get("Location"))
		}
	}
	rec := testutil.ServeHTTP(t, handler, http.MethodGet, "/?q=needle", nil, nil)
	if rec.Code != http.StatusFound {
		t.Errorf("valid query with no results did not redirect: status %d", rec.Code)
	}
}

func TestBasicSearchRedirects(t *testing.T) {
	cfg, handler := newPublicTokenTestServer(t)
	cfg.App.RedirectOnNoResults = false
	cfg.App.SearchURL = "https://search.example/find?q={query}&lang=en"
	const query = "tide & harbor/port + 50% #2"
	location := func(target string, status int, headers map[string]string) string {
		t.Helper()
		rec := testutil.ServeHTTP(t, handler, http.MethodGet, target, nil, headers)
		if rec.Code != status {
			t.Fatalf("GET %s: status %d, want %d", target, rec.Code, status)
		}
		return rec.Header().Get("Location")
	}
	for _, path := range []string{"/basic", "/"} {
		for _, bang := range []string{"!! " + query, query + " !!"} {
			got := location(path+"?q="+url.QueryEscape(bang), http.StatusFound, nil)
			u, err := url.Parse(got)
			if err != nil || u.Host != "search.example" || u.Path != "/find" || u.Query().Get("q") != query || u.Query().Get("lang") != "en" || u.Fragment != "" {
				t.Fatalf("external search lost query text: %q", got)
			}
		}
	}
	cfg.App.RedirectOnNoResults = true
	cfg.App.SearchURL = "https://search.example/find/{query}?lang=en"
	if got := location("/basic?q="+url.QueryEscape(query), http.StatusFound, nil); got != "https://search.example/find/tide%20%26%20harbor%2Fport%20%2B%2050%25%20%232?lang=en" {
		t.Errorf("external path search location = %q", got)
	}
	if err := model.UpdateHistory(0, "almanac", "https://saved.example/notes", "Private notes"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/basic", "/"} {
		location(path+"?q=almanac", http.StatusFound, nil)
	}
	headers := map[string]string{"Authorization": "Bearer " + cfg.App.AccessToken}
	location("/basic?q=almanac", http.StatusOK, headers)
	location("/basic?q=title%3A", http.StatusBadRequest, headers)
	location("/basic", http.StatusOK, headers)
}

func TestBasicSearchRejectsInvalidPageKey(t *testing.T) {
	_, handler := newPublicTokenTestServer(t)
	for _, key := range []string{"expired", `["unrelated","sort","key","fields"]`} {
		rec := testutil.ServeHTTP(t, handler, http.MethodGet, "/basic?q=journal&page_key="+url.QueryEscape(key), nil, nil)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "page key") || !strings.Contains(rec.Body.String(), `value="journal"`) {
			t.Errorf("invalid page key returned status %d without an editable diagnostic", rec.Code)
		}
	}
}

func TestSearchBackendErrorKeepsQueryLocal(t *testing.T) {
	cfg := testutil.InitModel(t)
	cfg.App.RedirectOnNoResults = true
	idx, err := indexer.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	idx.Close()
	handler := registerEndpoints(cfg, idx)
	for _, path := range []string{"/basic", "/"} {
		rec := testutil.ServeHTTP(t, handler, http.MethodGet, path+"?q=journal", nil, nil)
		if rec.Code != http.StatusInternalServerError || rec.Header().Get("Location") != "" {
			t.Errorf("%s on index error: status %d, Location %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestSearchHistoryErrorKeepsQueryLocal(t *testing.T) {
	cfg, handler := newTokenTestServer(t, false)
	cfg.App.RedirectOnNoResults = true
	if err := model.DB.Migrator().DropTable(&model.HistoryLink{}); err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Authorization": "Bearer " + cfg.App.AccessToken}
	for _, path := range []string{"/basic", "/"} {
		rec := testutil.ServeHTTP(t, handler, http.MethodGet, path+"?q=journal", nil, headers)
		if rec.Code != http.StatusInternalServerError || rec.Header().Get("Location") != "" {
			t.Errorf("%s on history error: status %d, Location %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestQueryWebSocketReportsErrorsAndRecovers(t *testing.T) {
	cfg, handler := newPublicTokenTestServer(t)
	server := httptest.NewServer(handler)
	defer server.Close()
	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/search", http.Header{"Origin": {cfg.Server.BaseURL}})
	if resp != nil {
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Error(err)
			}
		}()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"needle OR", "url_re:[", "type:(file OR pdf)", "needle"} {
		if err := conn.WriteJSON(map[string]string{"text": input}); err != nil {
			t.Fatal(err)
		}
		var result struct {
			Error string
			Query struct{ Text string }
			Total int
		}
		if err := conn.ReadJSON(&result); err != nil {
			t.Fatal(err)
		}
		if result.Query.Text != input {
			t.Errorf("response query = %q, want %q", result.Query.Text, input)
		}
		if input == "needle" {
			if result.Error != "" {
				t.Errorf("valid query error: %s", result.Error)
			}
		} else if !strings.Contains(result.Error, "at character") || result.Total != 0 {
			t.Errorf("invalid query response: %+v", result)
		}
	}
}
