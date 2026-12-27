package testutil

import (
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/server/model"
)

func Config(t testing.TB) *config.Config {
	t.Helper()
	cfg := config.CreateDefaultConfig()
	cfg.App.Directory = t.TempDir()
	if err := cfg.UpdateBaseURL(""); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func ModelConfig(t testing.TB) *config.Config {
	t.Helper()
	cfg := Config(t)
	cfg.Server.Database = "test.sqlite3"
	return cfg
}

func InitModel(t testing.TB) *config.Config {
	t.Helper()
	cfg := ModelConfig(t)
	InitModelWithConfig(t, cfg)
	return cfg
}

func InitModelWithConfig(t testing.TB, cfg *config.Config) {
	t.Helper()
	if err := model.Init(cfg); err != nil {
		t.Fatalf("failed to init test DB: %v", err)
	}
	if db, err := model.DB.DB(); err == nil {
		t.Cleanup(func() {
			_ = db.Close()
		})
	}
}

// Test accounts share a known password and a low cost hash so login tests can
// use real password verification. Each account still has its own row and token.
var fixturePasswordHash = sync.OnceValues(func() (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.MinCost)
	return string(hash), err
})

func CreateUser(t testing.TB, username string) *model.User {
	t.Helper()
	return createAccount(t, username, false)
}

func CreateAdmin(t testing.TB, username string) *model.User {
	t.Helper()
	return createAccount(t, username, true)
}

func createAccount(t testing.TB, username string, isAdmin bool) *model.User {
	t.Helper()
	hash, err := fixturePasswordHash()
	if err != nil {
		t.Fatalf("failed to hash test password: %v", err)
	}
	u := &model.User{Username: username, Password: hash, Token: rand.Text(), IsAdmin: isAdmin}
	if err := model.DB.Create(u).Error; err != nil {
		t.Fatalf("failed to create test user %q: %v", username, err)
	}
	return u
}

func WriteFile(t testing.TB, dir, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("failed to write test file %q: %v", path, err)
	}
	return path
}

// NewRequest uses Nogon's default Host for relative targets. Tests with a
// different public URL can pass an absolute target.
func NewRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	if strings.HasPrefix(target, "/") {
		req.Host = config.DefaultServerAddress
	}
	return req
}

func ServeHTTP(t testing.TB, handler http.Handler, method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := NewRequest(method, target, body)
	for k, v := range headers {
		if strings.EqualFold(k, "Host") {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}
