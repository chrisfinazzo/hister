// SPDX-License-Identifier: AGPL-3.0-or-later

package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/files"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

var setupCmd = &cobra.Command{
	Use:              "setup",
	Short:            "Set up a Nogon installation interactively",
	Args:             cobra.NoArgs,
	PersistentPreRun: skipRuntimeInitialization,
	SilenceUsage:     true,
	RunE:             runSetup,
}

func runSetup(cmd *cobra.Command, _ []string) error {
	in := cmd.InOrStdin()
	if input, ok := in.(*os.File); ok && !term.IsTerminal(input.Fd()) {
		return errors.New("setup requires an interactive terminal. See https://nogon.eu/docs/quickstart")
	}
	return setupConfiguration(bufio.NewReader(in), cmd.OutOrStdout())
}

func setupConfiguration(in *bufio.Reader, out io.Writer) error {
	filename, explicit := inspectionConfigSource()
	overrides := globalConfigOverrides()
	c, selected, err := config.LoadForInspection(filename, explicit, overrides...)
	if explicit && filename != "" && selected == "" && errors.Is(err, os.ErrNotExist) {
		// Only setup can create a missing, explicitly selected config.
		c, err = config.LoadDraftForInspection(filename, nil, overrides...)
	}
	if err == nil {
		err = c.Validate()
	}
	if err != nil {
		if selected != "" {
			return fmt.Errorf("configuration %q: %w", selected, err)
		}
		return err
	}
	stored, err := setupHasStoredData(c)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprint(out, `Nogon stores the search index and saved previews on the server and uses the database for accounts and other records.
Watched folders are read and processed on the server. Choosing a data directory does not enable folder watching.
CLI file imports extract content on the computer running the command and send prepared document fields to the server.

`); err != nil {
		return err
	}
	if selected != "" || stored {
		if err := showSetupConfig(out, c, selected); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, "Using the existing installation."); err != nil {
			return err
		}
		return showSetupStartup(out, c, selected)
	}

	destination, err := filepath.Abs(filename)
	if err != nil {
		return fmt.Errorf("resolve setup configuration path: %w", err)
	}
	settings := map[string]any{}
	if source := c.Source("app.directory"); source.Kind == "default" {
		answer, err := setupAnswer(in, out, fmt.Sprintf("Data directory [%q] ", c.App.Directory))
		if errors.Is(err, io.EOF) {
			return cancelSetup(out)
		}
		if err != nil {
			return err
		}
		if answer != "" {
			path, err := filepath.Abs(files.ExpandHome(answer))
			if err != nil {
				return fmt.Errorf("resolve data directory: %w", err)
			}
			settings["app"] = map[string]string{"directory": path}
		}
	} else if _, err := fmt.Fprintf(out, "The data directory is set by %s.\n", source.Name); err != nil {
		return err
	}

	raw, err := yaml.Marshal(settings)
	if err != nil {
		return err
	}
	draft, err := config.LoadDraftForInspection(destination, raw, overrides...)
	if err != nil {
		return err
	}
	if err := draft.Validate(); err != nil {
		return err
	}
	stored, err = setupHasStoredData(draft)
	if err != nil {
		return err
	}
	if stored {
		return errors.New("the selected data directory already contains Nogon data. Rerun setup with the existing configuration or NOGON_DATA_DIR")
	}
	if err := showSetupConfig(out, draft, destination); err != nil {
		return err
	}
	for {
		answer, err := setupAnswer(in, out, "Save this configuration? [y/N] ")
		if errors.Is(err, io.EOF) {
			return cancelSetup(out)
		}
		if err != nil {
			return err
		}
		switch strings.ToLower(answer) {
		case "", "n", "no":
			return cancelSetup(out)
		case "y", "yes":
			if err := saveSetupConfig(destination, explicit, draft, raw); err != nil {
				return err
			}
			if _, err := fmt.Fprintln(out, "Config file created."); err != nil {
				return err
			}
			return showSetupStartup(out, draft, destination)
		}
		if _, err := fmt.Fprintln(out, "Enter yes or no."); err != nil {
			return err
		}
	}
}

func saveSetupConfig(destination string, explicit bool, draft *config.Config, raw []byte) error {
	selected, err := config.ResolvePath(destination, explicit)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if selected != "" {
		return fmt.Errorf("config file %q already exists; rerun setup to review the existing configuration", selected)
	}
	stored, err := setupHasStoredData(draft)
	if err != nil {
		return err
	}
	if stored {
		return errors.New("the data directory now contains Nogon data; rerun setup to review the existing installation")
	}
	if err := writeDefaultConfigFile(destination, raw); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("config file %q already exists", destination)
		}
		return fmt.Errorf("create config file: %w", err)
	}
	return nil
}

func setupHasStoredData(c *config.Config) (bool, error) {
	stored, err := c.HasStoredData(c.App.Directory)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("inspect data directory %q: %w; choose an accessible app.directory or NOGON_DATA_DIR", c.App.Directory, err)
	}
	if stored {
		return true, nil
	}
	backend, path := c.DatabaseConnection()
	if backend == config.Psql {
		// A configured PostgreSQL database may contain existing users and data.
		// Setup inspects it as an existing installation without connecting to it.
		return true, nil
	}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("inspect SQLite database %q: %w; check server.database", path, err)
	}
	return true, nil
}

func showSetupConfig(out io.Writer, c *config.Config, filename string) error {
	backend := "SQLite"
	if db, _ := c.DatabaseConnection(); db == config.Psql {
		backend = "PostgreSQL"
	}
	_, err := fmt.Fprintf(out, `Config file: %q
Data directory: %q
Database: %s
Browser URL: %s

`, configSourceLabel(filename), c.App.Directory, backend, c.BaseURL(""))
	return err
}

func showSetupStartup(out io.Writer, c *config.Config, filename string) error {
	if filename != "" {
		startup := "Run nogon listen from this directory."
		discovered, _ := config.ResolvePath(defaultConfigFilename, false)
		const explicitStartup = "Run nogon listen --config followed by the config path shown above."
		if discovered != filename {
			startup = "This file needs an explicit path because of the default config search. " + explicitStartup
		} else if name, explicit := configEnvironmentSource(); explicit {
			selected, _ := config.ResolvePath(name, true)
			if selected != filename {
				startup = "A config environment variable changes the selected file. " + explicitStartup
			}
		}
		if _, err := fmt.Fprintln(out, startup); err != nil {
			return err
		}
	}
	source := c.Source("app.directory")
	switch source.Kind {
	case "file":
		_, err := fmt.Fprintln(out, "Nogon loads the selected data directory from this config.")
		return err
	case "environment":
		_, err := fmt.Fprintf(out, "Keep %s set when starting Nogon to use this data directory.\n", source.Name)
		return err
	}
	return nil
}

func setupAnswer(in *bufio.Reader, out io.Writer, prompt string) (string, error) {
	if _, err := fmt.Fprint(out, prompt); err != nil {
		return "", err
	}
	line, err := in.ReadString('\n')
	return strings.TrimSpace(line), err
}

func cancelSetup(out io.Writer) error {
	_, err := fmt.Fprintln(out, "Setup canceled. No configuration was written.")
	return err
}
