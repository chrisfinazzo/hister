// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/server/document"
	"github.com/asciimoo/nogon/server/model"
	"github.com/asciimoo/nogon/server/testutil"
)

func TestDocumentMutationsUsePersonalAliases(t *testing.T) {
	cfg, handler, idx, _ := newUserDeletionTestServer(t)
	user := testutil.CreateUser(t, "alice")
	cfg.Rules.Aliases["reading"] = "*"
	if err := model.SaveUserRules(user.ID, &config.Rules{Aliases: config.Aliases{
		"reading": "title:article OR title:manual sort:date",
		"latest":  "sort:date",
		"broken":  "title:",
	}}); err != nil {
		t.Fatal(err)
	}
	article := &document.Document{URL: "https://example.com/a", Title: "Article", UserID: user.ID}
	manual := &document.Document{URL: "https://example.com/b", Title: "Manual", UserID: user.ID}
	global := &document.Document{URL: manual.URL, Title: manual.Title}
	for _, doc := range []*document.Document{article, manual, global} {
		doc.Processed = true
		if err := idx.Add(doc); err != nil {
			t.Fatal(err)
		}
	}
	request := func(path, query string, dryRun bool, status int, key string) {
		t.Helper()
		body := fmt.Sprintf(`{"query":%q,"dry_run":%t,"changes":{"label":"selected"}}`, query, dryRun)
		resp := testutil.ServeHTTP(t, handler, http.MethodPost, path, strings.NewReader(body), map[string]string{
			"Authorization": "Bearer " + user.Token, "Origin": "nogon://", "Content-Type": "application/json",
		})
		if resp.Code != status || (key != "" && !strings.Contains(resp.Body.String(), key)) {
			t.Errorf("%s %s: status %d, body %s, want %d containing %q", path, query, resp.Code, resp.Body, status, key)
		}
	}
	for _, path := range []string{"/api/update", "/api/delete"} {
		for _, bad := range []string{"broken article", "latest"} {
			request(path, bad, false, http.StatusBadRequest, "")
		}
		request(path, "reading -title:article", true, http.StatusOK, `"matched":1`)
	}
	request("/api/update", "reading -title:article", false, http.StatusOK, `"updated":1`)
	if got := idx.GetByDocID(manual.ID()); got == nil || got.Label != "selected" {
		t.Errorf("alias update missed the manual: %+v", got)
	}
	request("/api/delete", "reading -title:article", false, http.StatusOK, `"deleted":1`)
	if idx.GetByDocID(manual.ID()) != nil {
		t.Error("alias deletion missed the manual")
	}
	for _, doc := range []*document.Document{article, global} {
		if got := idx.GetByDocID(doc.ID()); got == nil || got.Label != "" {
			t.Errorf("alias mutation affected %s", doc.ID())
		}
	}
}

func TestFailedRuleWritesKeepActiveRules(t *testing.T) {
	cfg, handler := newTokenTestServer(t, false)
	cfg.Rules.Skip.ReStrs = []string{"old-skip"}
	cfg.Rules.Aliases["existing"] = "old-value"
	if err := cfg.SaveRules(); err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "X-Access-Token": "secret"}
	readRules := func() string {
		t.Helper()
		resp := testutil.ServeHTTP(t, handler, http.MethodGet, "/api/rules", nil, headers)
		if resp.Code != http.StatusOK {
			t.Fatalf("read rules: %d %s", resp.Code, resp.Body)
		}
		return resp.Body.String()
	}
	cfg.App.Directory = filepath.Join(cfg.App.Directory, "missing")
	for _, tc := range []struct {
		path string
		form url.Values
	}{
		{"/api/rules", url.Values{"skip": {"new-skip"}}},
		{"/api/add_alias", url.Values{"alias-keyword": {"new"}, "alias-value": {"new-value"}}},
		{"/api/delete_alias", url.Values{"alias": {"existing"}}},
	} {
		before := readRules()
		resp := testutil.ServeHTTP(t, handler, http.MethodPost, tc.path, strings.NewReader(tc.form.Encode()), headers)
		if resp.Code != http.StatusInternalServerError {
			t.Fatalf("POST %s: status %d, want 500", tc.path, resp.Code)
		}
		if got := readRules(); got != before {
			t.Errorf("POST %s changed active rules after a failed save: %s", tc.path, got)
		}
	}
}

func TestRuleEditRequiresReadableUserRules(t *testing.T) {
	cfg, handler := newConfigurationTestServer(t, "user", "")
	cfg.Rules.Aliases["instance"] = "instance-value"
	user := testutil.CreateUser(t, "alice")
	const invalid = "{"
	if err := model.DB.Model(user).Update("rules_json", invalid).Error; err != nil {
		t.Fatal(err)
	}
	form := url.Values{"alias-keyword": {"new"}, "alias-value": {"new-value"}}
	headers := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "X-Access-Token": user.Token}
	resp := testutil.ServeHTTP(t, handler, http.MethodPost, "/nogon/api/add_alias", strings.NewReader(form.Encode()), headers)
	if resp.Code != http.StatusInternalServerError {
		t.Errorf("add alias with unreadable user rules: status %d, want 500", resp.Code)
	}
	saved, err := model.GetUserByID(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.RulesJSON != invalid || len(cfg.Rules.Aliases) != 1 {
		t.Errorf("failed edit changed user or instance rules: %q, %v", saved.RulesJSON, cfg.Rules.Aliases)
	}
}

func TestMutationDoesNotFallBackToInstanceAliases(t *testing.T) {
	cfg, handler, idx, user := newUserDeletionTestServer(t)
	cfg.Rules.Aliases["instance"] = "*"
	if err := model.DB.Model(user).Update("rules_json", "{").Error; err != nil {
		t.Fatal(err)
	}
	doc := &document.Document{URL: "https://example.com/a", Title: "Article", UserID: user.ID, Processed: true}
	if err := idx.Add(doc); err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Content-Type": "application/json", "X-Access-Token": user.Token, "Origin": "nogon://"}
	for _, path := range []string{"/api/update", "/api/delete"} {
		body := `{"query":"instance","changes":{"label":"selected"}}`
		resp := testutil.ServeHTTP(t, handler, http.MethodPost, path, strings.NewReader(body), headers)
		if resp.Code != http.StatusInternalServerError {
			t.Errorf("%s used a query without readable personal rules: status %d", path, resp.Code)
		}
	}
	if got := idx.GetByDocID(doc.ID()); got == nil || got.Label != "" {
		t.Error("unreadable personal rules allowed the instance alias to change a document")
	}
}

func TestSaveRulesPreservesOmittedRuleGroups(t *testing.T) {
	cfg, handler := newTokenTestServer(t, false)
	cfg.Rules.Allow.ReStrs = []string{"old-allow"}
	cfg.Rules.Skip.ReStrs = []string{"old-skip"}
	cfg.Rules.Priority.ReStrs = []string{"old-priority"}
	cfg.Rules.Versioning.ReStrs = []string{"old-versioning"}
	if err := cfg.SaveRules(); err != nil {
		t.Fatal(err)
	}

	rec := testutil.ServeHTTP(t, handler, http.MethodPost, "/api/rules",
		strings.NewReader(url.Values{"skip": {"new-skip"}}.Encode()),
		map[string]string{
			"Content-Type":   "application/x-www-form-urlencoded",
			"Origin":         "nogon://",
			"X-Access-Token": "secret",
		})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/rules status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	assertRulePatterns(t, "skip", cfg.Rules.Skip.ReStrs, []string{"new-skip"})
	assertRulePatterns(t, "allow", cfg.Rules.Allow.ReStrs, []string{"old-allow"})
	assertRulePatterns(t, "priority", cfg.Rules.Priority.ReStrs, []string{"old-priority"})
	assertRulePatterns(t, "versioning", cfg.Rules.Versioning.ReStrs, []string{"old-versioning"})
}

func TestSaveRulesClearsExplicitEmptyRuleGroup(t *testing.T) {
	cfg, handler := newTokenTestServer(t, false)
	cfg.Rules.Skip.ReStrs = []string{"old-skip"}
	cfg.Rules.Priority.ReStrs = []string{"old-priority"}
	cfg.Rules.Versioning.ReStrs = []string{"old-versioning"}
	if err := cfg.SaveRules(); err != nil {
		t.Fatal(err)
	}

	rec := testutil.ServeHTTP(t, handler, http.MethodPost, "/api/rules",
		strings.NewReader(url.Values{"versioning": {""}}.Encode()),
		map[string]string{
			"Content-Type":   "application/x-www-form-urlencoded",
			"Origin":         "nogon://",
			"X-Access-Token": "secret",
		})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/rules status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	assertRulePatterns(t, "skip", cfg.Rules.Skip.ReStrs, []string{"old-skip"})
	assertRulePatterns(t, "priority", cfg.Rules.Priority.ReStrs, []string{"old-priority"})
	assertRulePatterns(t, "versioning", cfg.Rules.Versioning.ReStrs, []string{})
}

func TestSaveUserRulesPreservesOmittedRuleGroups(t *testing.T) {
	cfg := testutil.Config(t)
	cfg.App.UserHandling = true
	cfg.Server.Address = "127.0.0.1:4433"
	if err := cfg.UpdateBaseURL("http://127.0.0.1:4433"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SaveRules(); err != nil {
		t.Fatal(err)
	}
	cfg.Server.Database = "test.sqlite3"
	testutil.InitModelWithConfig(t, cfg)
	sessionStore = newSessionStore([]byte(strings.Repeat("x", 32)), cfg.BaseURL(""), sessionMaxAge)
	user := testutil.CreateUser(t, "alice")
	rules := &config.Rules{
		Allow:      &config.Rule{ReStrs: []string{"old-allow"}},
		Skip:       &config.Rule{ReStrs: []string{"old-skip"}},
		Priority:   &config.Rule{ReStrs: []string{"old-priority"}},
		Versioning: &config.Rule{ReStrs: []string{"old-versioning"}},
		Aliases:    make(config.Aliases),
	}
	if err := rules.Compile(); err != nil {
		t.Fatal(err)
	}
	if err := model.SaveUserRules(user.ID, rules); err != nil {
		t.Fatal(err)
	}
	handler := registerEndpoints(cfg, newServerTestIndexer(t, cfg))

	rec := testutil.ServeHTTP(t, handler, http.MethodPost, "/api/rules",
		strings.NewReader(url.Values{"skip": {"new-skip"}}.Encode()),
		map[string]string{
			"Content-Type":   "application/x-www-form-urlencoded",
			"Origin":         "nogon://",
			"X-Access-Token": user.Token,
		})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/rules status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}

	saved, err := model.GetUserRules(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertRulePatterns(t, "skip", saved.Skip.ReStrs, []string{"new-skip"})
	assertRulePatterns(t, "allow", saved.Allow.ReStrs, []string{"old-allow"})
	assertRulePatterns(t, "priority", saved.Priority.ReStrs, []string{"old-priority"})
	assertRulePatterns(t, "versioning", saved.Versioning.ReStrs, []string{"old-versioning"})
}

func TestSaveAllowRules(t *testing.T) {
	cfg, handler := newTokenTestServer(t, false)
	headers := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": "nogon://", "X-Access-Token": "secret"}
	for _, tc := range []struct {
		patterns string
		status   int
		want     []string
	}{
		{"example.com docs.example.org example.com", http.StatusOK, []string{"example.com", "docs.example.org"}},
		{"[", http.StatusBadRequest, []string{"example.com", "docs.example.org"}},
		{"", http.StatusOK, []string{}},
	} {
		rec := testutil.ServeHTTP(t, handler, http.MethodPost, "/api/rules", strings.NewReader(url.Values{"allow": {tc.patterns}}.Encode()), headers)
		if rec.Code != tc.status {
			t.Fatalf("save %q: status = %d, body = %s", tc.patterns, rec.Code, rec.Body.String())
		}
		assertRulePatterns(t, "allow", cfg.Rules.Allow.ReStrs, tc.want)
		rec = testutil.ServeHTTP(t, handler, http.MethodGet, "/api/rules", nil, headers)
		var response struct {
			Allow []string `json:"allow"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Allow == nil {
			t.Fatal("allow response should be an array")
		}
		assertRulePatterns(t, "allow response", response.Allow, tc.want)
	}
}

func TestAllowRulesApplyToSubmissionsAndReindex(t *testing.T) {
	cfg, handler := newTokenTestServer(t, false)
	headers := map[string]string{"Content-Type": "application/json", "Origin": "nogon://", "X-Access-Token": "secret"}
	docs := []struct {
		url    string
		manual bool
		keep   bool
	}{
		{"https://allowed.example/page", false, true},
		{"https://other.example/page", false, false},
		{"https://allowed.example/private/page", false, false},
		{"https://other.example/manual", true, true},
		{"https://allowed.example/private/manual", true, true},
	}
	for _, d := range docs {
		body := fmt.Sprintf(`{"url":%q,"text":"Saved content","processed":true,"metadata":{"ignore_skip_rules":%t}}`, d.url, d.manual)
		rec := testutil.ServeHTTP(t, handler, http.MethodPost, "/api/add", strings.NewReader(body), headers)
		if rec.Code != http.StatusCreated {
			t.Fatalf("seed %s: status %d, %s", d.url, rec.Code, rec.Body.String())
		}
	}
	cfg.Rules.Allow.ReStrs = []string{`^https://allowed\.example/`}
	cfg.Rules.Skip.ReStrs = []string{`/private/`}
	if err := cfg.SaveRules(); err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		body := fmt.Sprintf(`{"url":%q,"text":"Updated content","processed":true,"metadata":{"ignore_skip_rules":%t}}`, d.url, d.manual)
		for _, endpoint := range []string{"/api/add", "/api/batch"} {
			payload := body
			if endpoint == "/api/batch" {
				payload = `{"ops":[{"op":"add",` + body[1:] + `]}`
			}
			rec := testutil.ServeHTTP(t, handler, http.MethodPost, endpoint, strings.NewReader(payload), headers)
			status := rec.Code
			if endpoint == "/api/batch" {
				var response batchResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
					t.Fatal(err)
				}
				if len(response.Results) != 1 {
					t.Fatalf("batch response = %s", rec.Body.String())
				}
				status = response.Results[0].Status
			}
			want := http.StatusNotAcceptable
			if d.keep {
				want = http.StatusCreated
			}
			if status != want {
				t.Errorf("%s %s: status = %d, want %d", endpoint, d.url, status, want)
			}
		}
	}
	// A stored manual override must not authorize a later automatic submission.
	rec := testutil.ServeHTTP(t, handler, http.MethodPost, "/api/add", strings.NewReader(`{"url":"https://other.example/manual","text":"automatic"}`), headers)
	if rec.Code != http.StatusNotAcceptable {
		t.Fatalf("automatic update status = %d", rec.Code)
	}
	// PDF rules must be checked before parsing or storing the file.
	rec = testutil.ServeHTTP(t, handler, http.MethodPost, "/api/add_pdf", strings.NewReader(`{"document":{"url":"https://other.example/file.pdf"},"pdf":"bm90IGEgcGRm"}`), headers)
	if rec.Code != http.StatusNotAcceptable {
		t.Fatalf("excluded PDF status = %d", rec.Code)
	}
	rec = testutil.ServeHTTP(t, handler, http.MethodPost, "/api/reindex", strings.NewReader(`{"detectLanguages":false}`), headers)
	if rec.Code != http.StatusOK {
		t.Fatalf("reindex: %d %s", rec.Code, rec.Body.String())
	}
	for _, d := range docs {
		rec := testutil.ServeHTTP(t, handler, http.MethodHead, "/api/document?url="+url.QueryEscape(d.url), nil, headers)
		want := http.StatusNotFound
		if d.keep {
			want = http.StatusOK
		}
		if rec.Code != want {
			t.Errorf("after reindex %s: status = %d, want %d", d.url, rec.Code, want)
		}
	}
}

func TestIndexingRulesFilterExtractedDocuments(t *testing.T) {
	for _, multiUser := range []bool{false, true} {
		for _, endpoint := range []string{"/api/add", "/api/batch"} {
			t.Run(fmt.Sprintf("multiUser=%t%s", multiUser, endpoint), func(t *testing.T) {
				cfg := testutil.Config(t)
				cfg.App.UserHandling = multiUser
				cfg.App.AccessToken = "secret"
				cfg.Server.Database = "test.sqlite3"
				if err := cfg.SaveRules(); err != nil {
					t.Fatal(err)
				}
				testutil.InitModelWithConfig(t, cfg)
				sessionStore = newSessionStore([]byte(strings.Repeat("x", 32)), cfg.BaseURL(""), sessionMaxAge)
				rules := &config.Rules{
					Allow: &config.Rule{ReStrs: []string{`^https://bsky\.app/profile/alice\.test/`}},
					Skip:  &config.Rule{ReStrs: []string{`/post/private$`}},
				}
				uid := uint(0)
				token := "secret"
				if multiUser {
					user := testutil.CreateUser(t, "alice")
					uid, token = user.ID, user.Token
					if err := model.SaveUserRules(uid, rules); err != nil {
						t.Fatal(err)
					}
					// Instance rules must not replace the submitting user's rules.
					cfg.Rules.Allow.ReStrs = []string{`^https://instance\.example/`}
				} else {
					cfg.Rules.Allow = rules.Allow
					cfg.Rules.Skip = rules.Skip
				}
				if err := cfg.SaveRules(); err != nil {
					t.Fatal(err)
				}
				idx := newServerTestIndexer(t, cfg)
				handler := registerEndpoints(cfg, idx)
				headers := map[string]string{"Content-Type": "application/json", "Origin": "nogon://", "X-Access-Token": token}
				const rootURL = "https://bsky.app/profile/alice.test/post/root"
				urls := []string{
					rootURL,
					"https://bsky.app/profile/bob.test/post/reply",
					"https://bsky.app/profile/alice.test/post/private",
				}
				for _, manual := range []bool{false, true} {
					d := document.Document{
						URL: rootURL,
						HTML: `<script type="application/ld+json">{
							"@type":"DiscussionForumPosting",
							"url":"https://bsky.app/profile/alice.test/post/root",
							"text":"Root post",
							"comment":[
								{"@type":"Comment","url":"https://bsky.app/profile/bob.test/post/reply","text":"Reply outside the allow rules"},
								{"@type":"Comment","url":"https://bsky.app/profile/alice.test/post/private","text":"Reply matching a skip rule"}
							]
						}</script>`,
					}
					d.SetIgnoreSkipRules(manual)
					var payload any = d
					if endpoint == "/api/batch" {
						payload = batchRequest{Ops: []batchOp{{Op: batchOpAdd, Document: d}}}
					}
					body, err := json.Marshal(payload)
					if err != nil {
						t.Fatal(err)
					}
					rec := testutil.ServeHTTP(t, handler, http.MethodPost, endpoint, strings.NewReader(string(body)), headers)
					status := rec.Code
					if endpoint == "/api/batch" {
						var response batchResponse
						if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
							t.Fatal(err)
						}
						if len(response.Results) != 1 {
							t.Fatalf("batch response = %s", rec.Body.String())
						}
						status = response.Results[0].Status
					}
					if status != http.StatusCreated {
						t.Fatalf("manual=%t: status = %d, body = %s", manual, status, rec.Body.String())
					}
					for _, reindex := range []bool{false, true} {
						if reindex {
							// Seed a saved thread from before the extractor was enabled.
							// Reindexing must filter the newly extracted replies too.
							d.Processed = true
							d.UserID = uid
							d.Text = "Saved thread"
							if err := idx.Add(&d); err != nil {
								t.Fatal(err)
							}
							if err := idx.Reindex(cfg.Rules, false, false, false, nil); err != nil {
								t.Fatal(err)
							}
						}
						for _, rawURL := range urls {
							doc := idx.GetByURLAndUser(rawURL, uid)
							want := manual || rawURL == rootURL
							if (doc != nil) != want {
								t.Fatalf("manual=%t reindex=%t: document %s stored=%t, want %t", manual, reindex, rawURL, doc != nil, want)
							}
							if manual && !doc.IgnoreSkipRules() {
								t.Errorf("manual override missing from %s", rawURL)
							}
						}
					}
				}
			})
		}
	}
}

func TestReindexAppliesDocumentOwnerRules(t *testing.T) {
	cfg := testutil.Config(t)
	cfg.App.UserHandling = true
	cfg.Server.Database = "test.sqlite3"
	if err := cfg.SaveRules(); err != nil {
		t.Fatal(err)
	}
	cfg.Rules.Allow.ReStrs = []string{`^https://public\.example/`}
	if err := cfg.Rules.Compile(); err != nil {
		t.Fatal(err)
	}
	testutil.InitModelWithConfig(t, cfg)
	alice := testutil.CreateUser(t, "alice")
	bob := testutil.CreateUser(t, "bob")
	for _, u := range []*model.User{alice, bob} {
		rules := &config.Rules{Allow: &config.Rule{ReStrs: []string{`^https://` + u.Username + `\.example/`}}}
		if err := model.SaveUserRules(u.ID, rules); err != nil {
			t.Fatal(err)
		}
	}
	idx := newServerTestIndexer(t, cfg)
	docs := []struct {
		url    string
		owner  uint
		manual bool
		keep   bool
	}{
		{"https://alice.example/page", alice.ID, false, true},
		{"https://alice.example/page", bob.ID, false, false},
		{"https://outside.example/manual", bob.ID, true, true},
		{"https://public.example/page", 0, false, true},
		{"https://outside.example/page", 0, false, false},
	}
	for _, d := range docs {
		doc := &document.Document{URL: d.url, UserID: d.owner, Text: "Saved content", Processed: true}
		doc.SetIgnoreSkipRules(d.manual)
		if err := idx.Add(doc); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := idx.Reindex(cfg.Rules, false, false, false, nil); err != nil {
			t.Fatal(err)
		}
		for _, d := range docs {
			got := idx.GetByURLAndUser(d.url, d.owner)
			if (got != nil) != d.keep {
				t.Errorf("user %d URL %s retained=%v, want %v", d.owner, d.url, got != nil, d.keep)
			}
		}
	}
}

func TestUserRulesInitializeAllow(t *testing.T) {
	for _, raw := range []string{"", `{}`, `{"allow":null}`, `{"skip":["private"]}`} {
		rules, err := (&model.User{RulesJSON: raw}).ParseRules()
		if err != nil {
			t.Fatal(err)
		}
		if rules.Allow == nil || len(rules.Allow.ReStrs) != 0 {
			t.Fatalf("unexpected allow rules for %s", raw)
		}
		if rules.IsSkip("https://example.com/public") {
			t.Fatal("legacy rules unexpectedly restrict public URLs")
		}
	}
}

func assertRulePatterns(t *testing.T, label string, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s rules = %#v, want %#v", label, got, want)
	}
}
