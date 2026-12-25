// SPDX-License-Identifier: AGPL-3.0-or-later

package cmd

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/asciimoo/nogon/config"

	"gopkg.in/yaml.v3"
)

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

func TestSetupSavesReviewedStorageChoice(t *testing.T) {
	dir := setupTestHome(t)
	filename := filepath.Join(dir, "settings", "nogon.yml")
	data := filepath.Join(dir, "Search data")
	out, err := executeSetup(t, strings.NewReader(data+"\nyes\n"), "--config", filename)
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
			out, err := executeSetup(t, strings.NewReader(data+"\nyes\n"), "--config", filename)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "nogon listen") || !strings.Contains(out, "loads the selected data directory from this config") {
				t.Errorf("setup did not explain startup with the discovered config: %s", out)
			}
			if strings.Contains(out, "nogon listen --config") != overridden {
				t.Errorf("setup gave the wrong config argument guidance: %s", out)
			}
		})
	}
}

func TestSetupAcceptsDefaultAndRestartsWithoutWriting(t *testing.T) {
	dir := setupTestHome(t)
	filename := filepath.Join(dir, "config.yml")
	out, err := executeSetup(t, strings.NewReader("\ny\n"))
	if err != nil || !strings.Contains(out, "Config file created") {
		t.Fatalf("setup with defaults = %v, output = %q", err, out)
	}
	if raw, err := os.ReadFile(filename); err != nil || string(raw) != "{}\n" {
		t.Fatalf("config with defaults = %q, %v", raw, err)
	}
	t.Run("rerun", func(t *testing.T) {
		out, err := executeSetup(t, strings.NewReader("\ny\n"))
		if err != nil || !strings.Contains(out, "Using the existing installation") || strings.Contains(out, "Save this configuration?") {
			t.Fatalf("rerun = %v, output = %q", err, out)
		}
		if raw, err := os.ReadFile(filename); err != nil || string(raw) != "{}\n" {
			t.Fatalf("rerun changed existing config: %q, %v", raw, err)
		}
	})
}

func TestSetupCancellationDoesNotCreateFiles(t *testing.T) {
	for _, input := range []string{"", "\n", "\nno\n", "\nyes"} {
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
			out, err := executeSetup(t, strings.NewReader("\nyes\n"))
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
	out, err := executeSetup(t, strings.NewReader("\nyes\n"))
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
	out, err := executeSetup(t, strings.NewReader("yes\n"))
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
	for _, scenario := range []string{"invalid config", "inaccessible storage", "ambiguous storage"} {
		t.Run(scenario, func(t *testing.T) {
			dir := setupTestHome(t)
			want := "app.directory"
			switch scenario {
			case "invalid config":
				writeSetupTestFile(t, filepath.Join(dir, ".histerrc"), "server: [")
				want = "invalid configuration YAML"
			case "inaccessible storage":
				data := filepath.Join(dir, "data-file")
				writeSetupTestFile(t, data, "not a directory")
				t.Setenv("NOGON_DATA_DIR", data)
			case "ambiguous storage":
				for _, name := range []string{"nogon", "hister"} {
					writeSetupTestFile(t, filepath.Join(setupTestDataRoot(dir), name, "rules.json"), "{}")
				}
			}
			out, err := executeSetup(t, strings.NewReader("\nyes\n"))
			if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(out, "Save this configuration?") {
				t.Fatalf("setup = %v, output = %q, want %q error before save", err, out, want)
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
			input := io.MultiReader(strings.NewReader("\n"), setupTestReader(func(p []byte) (int, error) {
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
