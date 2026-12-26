// SPDX-License-Identifier: AGPL-3.0-or-later

package cmd

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/asciimoo/nogon/client"
	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/files"
	"github.com/asciimoo/nogon/server/vectorstore"

	"github.com/charmbracelet/colorprofile"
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
	out := colorprofile.NewWriter(cmd.OutOrStdout(), os.Environ())
	if os.Getenv("NO_COLOR") != "" {
		out.Profile = colorprofile.NoTTY
	}
	return setupConfiguration(cmd.Context(), bufio.NewReader(in), out)
}

func setupConfiguration(ctx context.Context, in *bufio.Reader, out io.Writer) error {
	filename, explicit := inspectionConfigSource()
	overrides := globalConfigOverrides()
	c, selected, err := config.LoadForInspection(filename, explicit, overrides...)
	if explicit && filename != "" && selected == "" && errors.Is(err, os.ErrNotExist) {
		// Only setup can create a missing, explicitly selected config.
		c, err = config.LoadDraftForInspection(filename, nil, overrides...)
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

Press Enter to accept the default shown in brackets. When several answers are listed, the default is capitalized.

`); err != nil {
		return err
	}
	if selected != "" || stored {
		if err := c.Validate(); err != nil {
			return fmt.Errorf("configuration %q: %w", configSourceLabel(selected), err)
		}
		if err := showSetupConfig(out, c, selected); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, cliInfoStyle.Render("Using the existing installation.")); err != nil {
			return err
		}
		return setupExisting(ctx, in, out, c, selected)
	}

	destination, err := filepath.Abs(filename)
	if err != nil {
		return fmt.Errorf("resolve setup configuration path: %w", err)
	}
	appSettings := map[string]any{}
	if source := c.Source("app.directory"); source.Kind == "default" {
		answer, err := setupAnswer(in, out, fmt.Sprintf("Data directory [%s] ", cliInfoStyle.Render(strconv.Quote(c.App.Directory))))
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
			appSettings["directory"] = path
		}
	} else if _, err := fmt.Fprintf(out, "The data directory is set by %s.\n", cliInfoStyle.Render(source.Name)); err != nil {
		return err
	}

	sharedURL, err := promptSetupAccess(in, out)
	if errors.Is(err, io.EOF) {
		return cancelSetup(out)
	}
	if err != nil {
		return err
	}
	settings := setupAccessSettings(appSettings, sharedURL)
	raw, err := yaml.Marshal(settings)
	if err != nil {
		return err
	}
	draft, err := config.LoadDraftForInspection(destination, raw, overrides...)
	if err != nil {
		return err
	}
	if err := validateSetupAccess(draft, sharedURL); err != nil {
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
	save, err := confirmSetup(in, out, "Save this configuration?", true)
	if err != nil {
		return err
	}
	if !save {
		return cancelSetup(out)
	}
	if err := saveSetupConfig(destination, explicit, draft, raw); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, cliSuccessStyle.Render("Config file created.")); err != nil {
		return err
	}
	if err := showSetupStartup(out, draft, destination, sharedURL != ""); err != nil {
		return err
	}
	return setupBrowser(ctx, in, out, draft)
}

func promptSetupAccess(in *bufio.Reader, out io.Writer) (string, error) {
	for {
		answer, err := setupAnswer(in, out, "Access from this computer (personal) or across the network (shared)? [personal] ")
		if err != nil {
			return "", err
		}
		switch strings.ToLower(answer) {
		case "", "personal", "p":
			return "", nil
		case "shared", "s":
			address, err := promptSetupSharedURL(in, out)
			if err != nil || address != "" {
				return address, err
			}
		default:
			if _, err := fmt.Fprintln(out, cliErrorStyle.Render("Enter personal or shared.")); err != nil {
				return "", err
			}
		}
	}
}

func promptSetupSharedURL(in *bufio.Reader, out io.Writer) (string, error) {
	if _, err := fmt.Fprintln(out, "Shared access uses individual accounts and an HTTPS reverse proxy. See https://nogon.eu/docs/server-setup"); err != nil {
		return "", err
	}
	for {
		answer, err := setupAnswer(in, out, "HTTPS address users will open in their browser, including any path prefix [Enter to go back] ")
		if err != nil || answer == "" {
			return "", err
		}
		u, err := url.Parse(answer)
		if err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" {
			if port, err := net.LookupPort("tcp", u.Port()); err == nil && (port > 0 || u.Port() == "") {
				return strings.TrimRight(u.String(), "/"), nil
			}
		}
		if _, err := fmt.Fprintln(out, cliErrorStyle.Render("Enter a valid HTTPS URL with a hostname and no credentials, query, or fragment.")); err != nil {
			return "", err
		}
	}
}

func setupAccessSettings(app map[string]any, sharedURL string) map[string]any {
	settings := map[string]any{}
	server := map[string]string{}
	address := config.DefaultServerAddress
	if !setupLocalListener(address) {
		_, port, _ := net.SplitHostPort(address)
		if port == "" || port == "0" {
			port = "4433"
		}
		address = net.JoinHostPort("127.0.0.1", port)
		server["address"] = address
	}
	if sharedURL != "" {
		app["user_handling"] = true
		app["public"] = false
		server["address"] = address
		server["base_url"] = sharedURL
	} else if config.DefaultServerBaseURL != "" {
		// Derive the personal browser URL from the local listener.
		server["base_url"] = ""
	}
	if len(app) > 0 {
		settings["app"] = app
	}
	if len(server) > 0 {
		settings["server"] = server
	}
	return settings
}

func setupLocalListener(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || !setupLoopbackIP(host) {
		return false
	}
	number, err := net.LookupPort("tcp", port)
	return err == nil && number > 0
}

func setupLoopbackIP(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

func validateSetupAccess(c *config.Config, sharedURL string) error {
	reject := func(path, requirement string) error {
		if source := c.Source(path); source.Kind == "environment" || source.Kind == "flag" {
			return fmt.Errorf("%s sets %s, which must %s for this setup", source.Name, path, requirement)
		}
		return fmt.Errorf("%s must %s for this setup", path, requirement)
	}
	switch {
	case !setupLocalListener(c.Server.Address):
		return reject("server.address", "use a loopback IP and a nonzero port")
	case c.App.Public:
		return reject("app.public", "be disabled")
	case c.Server.ProxyAuthHeader != "":
		return reject("server.proxy_auth_header", "be empty")
	case sharedURL != "":
		if !c.App.UserHandling {
			return reject("app.user_handling", "be enabled")
		}
		if strings.TrimRight(c.Server.BaseURL, "/") != sharedURL {
			return reject("server.base_url", "match the selected HTTPS URL")
		}
		if c.Server.OAuthOnly {
			return reject("server.oauth_only", "be disabled to allow the first administrator to sign in")
		}
	case c.App.UserHandling:
		return reject("app.user_handling", "be disabled for personal access")
	case c.Server.BaseURL != "":
		u, err := url.Parse(c.Server.BaseURL)
		if err != nil || !setupLocalHost(u.Hostname()) {
			return reject("server.base_url", "use a loopback address for personal access")
		}
	}
	return nil
}

func setupLocalHost(host string) bool {
	return strings.EqualFold(host, "localhost") || setupLoopbackIP(host)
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
	access := "no sign in required"
	switch {
	case c.App.UserHandling:
		access = "individual accounts"
	case c.App.AccessToken != "":
		access = "server access token"
	}
	if c.App.Public {
		access += " with public search enabled"
	}
	label := cliInfoStyle.Bold(true).Render
	value := cliInfoStyle.Render
	_, err := fmt.Fprintf(out, "%s %s\n%s %s\n%s %s\n%s %s\n%s %s\n%s %s\n\n",
		label("Config file:"), value(strconv.Quote(configSourceLabel(filename))),
		label("Data directory:"), value(strconv.Quote(c.App.Directory)),
		label("Database:"), value(backend),
		label("Listen address:"), value(strconv.Quote(c.Server.Address)),
		label("Browser URL:"), value(c.BaseURL("")),
		label("Access:"), value(access),
	)
	return err
}

func setupConfigPathWarning(filename string) string {
	if filename == "" {
		return ""
	}
	discovered, _ := config.ResolvePath(defaultConfigFilename, false)
	if discovered != filename {
		return "This file needs an explicit path because of the default config search."
	}
	if name, explicit := configEnvironmentSource(); explicit {
		selected, _ := config.ResolvePath(name, true)
		if selected != filename {
			return "A config environment variable changes the selected file."
		}
	}
	return ""
}

func showSetupStartup(out io.Writer, c *config.Config, filename string, freshShared bool) error {
	warning := setupConfigPathWarning(filename)
	source := c.Source("app.directory")
	switch source.Kind {
	case "file":
		if _, err := fmt.Fprintln(out, "Nogon loads the selected data directory from this config."); err != nil {
			return err
		}
	case "environment":
		if _, err := fmt.Fprintf(out, "Keep %s set when starting Nogon to use this data directory.\n", cliInfoStyle.Render(source.Name)); err != nil {
			return err
		}
		if c.App.UserHandling {
			if _, err := fmt.Fprintln(out, "Use the same data directory when creating accounts offline."); err != nil {
				return err
			}
		}
	}
	switch {
	case (c.App.UserHandling || c.App.AccessToken != "") && !setupSecureURL(c.BaseURL("")):
		if _, err := fmt.Fprintln(out, cliErrorStyle.Render("Use HTTPS before signing in over the network.")); err != nil {
			return err
		}
	case c.App.UserHandling:
		if err := showSetupAdmin(out, c, freshShared, warning != ""); err != nil {
			return err
		}
	case c.App.AccessToken != "":
		if _, err := fmt.Fprintln(out, "Sign in with the access token configured for this installation."); err != nil {
			return err
		}
	}
	if warning != "" {
		if _, err := fmt.Fprintln(out, warning); err != nil {
			return err
		}
	}
	if filename == "" {
		_, err := fmt.Fprintln(out, "Run "+cliInfoStyle.Render("nogon listen")+" from this directory.")
		return err
	}
	_, err := fmt.Fprintln(out, "Run "+cliInfoStyle.Render(setupListenCommand(filename)))
	return err
}

func setupListenCommand(filename string) string {
	quote := `'"'"'`
	if runtime.GOOS == "windows" {
		quote = "''"
	}
	return "nogon listen --config '" + strings.ReplaceAll(filename, "'", quote) + "'"
}

func showSetupAdmin(out io.Writer, c *config.Config, freshShared, explicitConfig bool) error {
	if freshShared {
		if _, err := fmt.Fprintf(out, "Configure your HTTPS reverse proxy to forward requests to %s.\n", cliInfoStyle.Render(c.Server.Address)); err != nil {
			return err
		}
	} else if c.Server.OAuthOnly || c.Server.ProxyAuthHeader != "" {
		_, err := fmt.Fprintln(out, "Sign in with an existing administrator account through the configured authentication provider.")
		return err
	} else if _, err := fmt.Fprintln(out, "Sign in with an existing administrator account. For an unfinished installation, create the first administrator as follows."); err != nil {
		return err
	}
	const createAdmin = "nogon user create --offline --admin USERNAME"
	bootstrap := "With Nogon stopped, run " + cliInfoStyle.Render(createAdmin) + "."
	if explicitConfig {
		bootstrap = "With Nogon stopped, run " + cliInfoStyle.Render(createAdmin+" --config") + " followed by the config path shown above."
	}
	if _, err := fmt.Fprintln(out, bootstrap+" The command prompts for a password."); err != nil {
		return err
	}
	_, err := fmt.Fprintln(out, "After the administrator exists, start Nogon or reconnect to the running server.")
	return err
}

const setupRetryConnectionPrompt = "Retry the connection check?"

func setupExisting(ctx context.Context, in *bufio.Reader, out io.Writer, c *config.Config, filename string) error {
	for {
		if _, err := fmt.Fprint(out, `
1. Check server access
2. Verify your first search
3. Set up the browser extension
4. Set up semantic search
`); err != nil {
			return err
		}
		choice, err := setupAnswer(in, out, "Choose a setup step [Enter to finish] ")
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch choice {
		case "":
			return nil
		case "1":
			err = setupExistingAccess(ctx, in, out, c, filename)
		case "2", "3":
			err = guideExistingSetupBrowser(ctx, in, out, c, filename, choice == "3")
		case "4":
			err = setupSemanticSearch(ctx, in, out, c)
		default:
			_, err = fmt.Fprintln(out, cliErrorStyle.Render("Enter a number from the menu."))
		}
		if err != nil {
			return err
		}
	}
}

func setupExistingAccess(ctx context.Context, in *bufio.Reader, out io.Writer, c *config.Config, filename string) error {
	remote, err := checkExistingSetupServer(ctx, out, c, filename)
	if err != nil {
		return err
	}
	remote, err = waitForSetupAccess(ctx, in, out, c, remote, setupRetryConnectionPrompt)
	if err != nil || remote != nil {
		return err
	}
	_, err = fmt.Fprintln(out, cliInfoStyle.Render("Access verification pending."))
	return err
}

func guideExistingSetupBrowser(ctx context.Context, in *bufio.Reader, out io.Writer, c *config.Config, filename string, extensionOnly bool) error {
	remote, err := checkExistingSetupServer(ctx, out, c, filename)
	if err != nil || remote == nil {
		return err
	}
	allowed, err := checkSetupBrowserPolicy(out, c, remote)
	if err != nil || !allowed {
		return err
	}
	if extensionOnly {
		return showSetupBrowserExtension(out, c, remote.AuthMode)
	}
	_, err = verifySetupFirstSearch(in, out, c, false)
	return err
}

func checkExistingSetupServer(ctx context.Context, out io.Writer, c *config.Config, filename string) (*client.ServerConfig, error) {
	remote, listenerReady, err := checkSetupReachability(ctx, out, c)
	if err != nil {
		return nil, err
	}
	if remote == nil && !listenerReady {
		return nil, showSetupStartup(out, c, filename, false)
	}
	if note := setupConfigPathWarning(filename); note != "" {
		_, err = fmt.Fprintln(out, note, "On the next startup, use "+cliInfoStyle.Render(setupListenCommand(filename)))
	}
	return remote, err
}

func setupBrowser(ctx context.Context, in *bufio.Reader, out io.Writer, c *config.Config) error {
	remote, err := waitForSetupAccess(ctx, in, out, c, nil, "Check the connection at the browser URL shown above?")
	if err != nil {
		return err
	}
	if remote == nil {
		_, err := fmt.Fprintln(out, cliInfoStyle.Render("Access verification pending. First search pending."), "Rerun setup to continue.")
		return err
	}
	if err := showSetupBrowserExtension(out, c, remote.AuthMode); err != nil {
		return err
	}
	confirmed, err := verifySetupFirstSearch(in, out, c, true)
	if err != nil || !confirmed {
		return err
	}
	return setupSemanticSearch(ctx, in, out, c)
}

func waitForSetupAccess(ctx context.Context, in *bufio.Reader, out io.Writer, c *config.Config, remote *client.ServerConfig, prompt string) (*client.ServerConfig, error) {
	for {
		if remote == nil {
			check, err := confirmSetup(in, out, prompt, true)
			if err != nil || !check {
				return nil, err
			}
			remote, _, err = checkSetupReachability(ctx, out, c)
			if err != nil {
				return nil, err
			}
			prompt = setupRetryConnectionPrompt
			if remote == nil {
				continue
			}
		}
		verified, err := verifySetupAccess(ctx, in, out, c, remote)
		if err != nil {
			return nil, err
		}
		if verified {
			return remote, nil
		}
		remote = nil
	}
}

func checkSetupReachability(ctx context.Context, out io.Writer, c *config.Config) (*client.ServerConfig, bool, error) {
	browserURL, err := url.Parse(c.BaseURL(""))
	if err != nil {
		return nil, false, errors.New("invalid browser URL")
	}
	var listenerReady bool
	if browserURL.Scheme != "http" || browserURL.Host != c.Server.Address {
		listenerReady, err = checkSetupListener(ctx, out, c.Server)
		if err != nil {
			return nil, false, err
		}
	}
	remote, err := fetchSetupServerConfig(ctx, c.BaseURL(""), "")
	if err != nil {
		return nil, listenerReady, showSetupBrowserFailure(out, setupBrowserRequestError(err, c.BasePathPrefix()))
	}
	if !supportedServerAuthMode(remote.AuthMode) {
		return nil, listenerReady, showSetupBrowserFailure(out, "Response is not a supported Nogon configuration. Check the browser URL and reverse proxy.")
	}
	_, err = fmt.Fprintln(out, cliSuccessStyle.Render("✓ Nogon server is reachable at the browser URL."))
	return remote, listenerReady, err
}

func checkSetupListener(ctx context.Context, out io.Writer, server config.Server) (bool, error) {
	network, address, err := server.ListenEndpoint()
	if err != nil {
		return false, err
	}
	if network == "tcp" {
		host, port, _ := net.SplitHostPort(address)
		switch host {
		case "":
			address = net.JoinHostPort("localhost", port)
		case "0.0.0.0":
			address = net.JoinHostPort("127.0.0.1", port)
		case "::":
			address = net.JoinHostPort("::1", port)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "http://localhost/health", nil)
	if err != nil {
		return false, err
	}
	dialer := &net.Dialer{}
	hc := setupHTTPClient(2 * time.Second)
	// Bypass HTTP proxies and dial the configured TCP or Unix listener directly.
	hc.Transport = &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, address)
		},
	}
	defer hc.CloseIdleConnections()
	response, err := hc.Do(req)
	if err != nil {
		_, err := fmt.Fprintln(out, cliErrorStyle.Render(fmt.Sprintf("Local listener at %q did not answer the health check.", server.Address)))
		return false, err
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, err := fmt.Fprintln(out, cliErrorStyle.Render(fmt.Sprintf("Local listener health check returned HTTP %d at %q.", response.StatusCode, server.Address)))
		return false, err
	}
	_, err = fmt.Fprintln(out, cliSuccessStyle.Render(fmt.Sprintf("✓ Local listener is reachable at %q.", server.Address)))
	return true, err
}

func showSetupBrowserFailure(out io.Writer, message string) error {
	_, err := fmt.Fprintln(out, "Browser URL check failed.", cliErrorStyle.Render(message), "Run "+cliInfoStyle.Render("nogon doctor")+" with the same configuration for further diagnostics.")
	return err
}

func setupBrowserRequestError(err error, prefix string) string {
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return "TLS certificate verification failed. Check that the reverse proxy serves a trusted certificate for the browser hostname."
	}
	if status, ok := errors.AsType[*client.HTTPError](err); ok {
		switch status.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
			return fmt.Sprintf("The browser URL returned an unexpected redirect (HTTP %d). Check the configured URL and the reverse proxy's redirect rules.", status.StatusCode)
		case http.StatusNotFound:
			if prefix != "" {
				return fmt.Sprintf("The browser URL returned HTTP 404. Check that the reverse proxy preserves the %q path prefix and that Nogon uses the same browser URL.", prefix)
			}
			return "The browser URL returned HTTP 404. Check the proxy route and verify that the browser URL includes Nogon's path prefix if one is configured."
		}
	}
	if failure, ok := errors.AsType[net.Error](err); errors.Is(err, context.DeadlineExceeded) || (ok && failure.Timeout()) {
		return "The browser URL check timed out. Check network access and the reverse proxy."
	}
	return diagnosticRequestError(err)
}

func checkSetupBrowserPolicy(out io.Writer, c *config.Config, remote *client.ServerConfig) (bool, error) {
	if c.App.UserHandling && !c.App.Public && (remote.AuthMode != "user" || remote.Public) {
		_, err := fmt.Fprintln(out, cliErrorStyle.Render("This URL must serve a private instance with individual user accounts."), "Check the proxy and the config used by the running server.")
		return false, err
	}
	if remote.AuthMode != "none" && !setupSecureURL(c.BaseURL("")) {
		_, err := fmt.Fprintln(out, cliErrorStyle.Render("Use HTTPS at the browser URL before signing in over the network."))
		return false, err
	}
	return true, nil
}

func verifySetupAccess(ctx context.Context, in *bufio.Reader, out io.Writer, c *config.Config, remote *client.ServerConfig) (bool, error) {
	allowed, err := checkSetupBrowserPolicy(out, c, remote)
	if err != nil || !allowed {
		return false, err
	}
	if remote.AuthMode == "none" {
		_, err := fmt.Fprintln(out, "Anyone who can reach this server can use it without signing in.")
		return true, err
	}
	if c.App.AccessToken != "" {
		useToken, err := confirmSetup(in, out, "Check the configured access token at this URL?", false)
		if err != nil {
			return false, err
		}
		if useToken {
			verified, err := checkSetupAccessToken(ctx, out, c, remote.AuthMode)
			if err != nil {
				return false, err
			}
			if verified {
				return true, nil
			}
		}
	}
	return confirmSetupBrowserSignIn(in, out, remote.AuthMode)
}

func setupSecureURL(address string) bool {
	u, err := url.Parse(address)
	return err == nil && (u.Scheme == "https" || (u.Scheme == "http" && setupLocalHost(u.Hostname())))
}

func fetchSetupServerConfig(ctx context.Context, address, token string) (*client.ServerConfig, error) {
	c := client.New(address, client.WithHTTPClient(setupHTTPClient(10*time.Second)), client.WithUserAgent(UserAgent), client.WithAccessToken(token))
	return c.FetchConfigContext(ctx)
}

func setupHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func checkSetupAccessToken(ctx context.Context, out io.Writer, c *config.Config, mode string) (bool, error) {
	remote, err := fetchSetupServerConfig(ctx, c.BaseURL(""), c.App.AccessToken)
	if err != nil {
		message := diagnosticRequestError(err)
		if status, ok := errors.AsType[*client.HTTPError](err); ok && (status.StatusCode == http.StatusUnauthorized || status.StatusCode == http.StatusForbidden) {
			message = "The configured access token was rejected."
		}
		_, err := fmt.Fprintln(out, cliErrorStyle.Render(message))
		return false, err
	}
	if remote.AuthMode != mode || !remote.Authenticated {
		_, err := fmt.Fprintln(out, cliErrorStyle.Render("The configured access token was rejected."))
		return false, err
	}
	if mode == "user" {
		if !remote.CanConfigure {
			_, err := fmt.Fprintln(out, cliInfoStyle.Render("The token belongs to an authenticated user."), "Verify an administrator account to continue.")
			return false, err
		}
		if !c.App.Public && remote.Public {
			_, err := fmt.Fprintln(out, cliErrorStyle.Render("The server allows anonymous searches."), "Check the config used by the running server.")
			return false, err
		}
		_, err := fmt.Fprintln(out, cliSuccessStyle.Render("Administrator access verified."))
		return true, err
	}
	_, err = fmt.Fprintln(out, cliSuccessStyle.Render("Authenticated access verified."))
	return true, err
}

func confirmSetupBrowserSignIn(in *bufio.Reader, out io.Writer, mode string) (bool, error) {
	instruction := "Open Nogon in your browser and sign in with the server access token."
	if mode == "user" {
		instruction = "Sign in to Nogon in your browser and open Instance settings to confirm administrator access."
	}
	if _, err := fmt.Fprintln(out, instruction); err != nil {
		return false, err
	}
	confirmed, err := confirmSetup(in, out, "Did you verify sign in in your browser?", true)
	if err != nil || !confirmed {
		return false, err
	}
	_, err = fmt.Fprintln(out, cliSuccessStyle.Render("Browser sign in confirmed."))
	return true, err
}

func showSetupBrowserExtension(out io.Writer, c *config.Config, authMode string) error {
	auth := "Leave Access Token blank and choose Save Settings."
	switch authMode {
	case "token":
		auth = "Sign in to Nogon with the server access token. Enter the same token in the extension's Access Token field and choose Save Settings."
	case "user":
		auth = `For a browser session, sign in to Nogon in the same browser. Leave Access Token blank, choose Save Settings, then select Authenticate with Browser Session.
You can also enter a personal access token and choose Save Settings.
Keep Submit as public documents off to save the page to your account.`
	}
	_, err := fmt.Fprintf(out, `
Open Nogon at %s.
Install the browser extension using %s
The extension sends the rendered page, including content visible while signed in, to your Nogon server.
Turn off Automatic indexing in the extension popup before opening your test page.
In the extension options, set Server URL to %s.
%s
Open a page you want to keep, then select %s in the extension popup.
`, cliInfoStyle.Render(c.BaseURL("")), cliInfoStyle.Render("https://nogon.eu/docs/browser-extension"),
		cliInfoStyle.Render(c.BaseURL("")), auth, cliBoldStyle.Render("Index this page now"))
	return err
}

func verifySetupFirstSearch(in *bufio.Reader, out io.Writer, c *config.Config, includedExtension bool) (bool, error) {
	intro := "If Nogon requires sign in, sign in before saving and searching.\nUse"
	pending := cliInfoStyle.Render("First search pending.")
	retry := `If the server requires sign in, search with the account or token that saved the page.
If the page was skipped, choose another page. After saving, give Nogon a moment to finish indexing and search again.
`
	if includedExtension {
		intro = "Without the extension, use"
		pending += " Rerun setup when you are ready to try again."
		retry = "If the extension shows Server unreachable, check its Server URL and use Retry when Nogon is running.\n" + retry
	}
	if _, err := fmt.Fprintf(out, `
%s %s at %s.
Enter a page URL and a title or text you want to search for, then choose Save. Nogon stores the fields you enter.

Search Nogon for a distinctive phrase from the saved title or text and look for the matching URL.
`, intro, cliBoldStyle.Render("Add a page"), cliInfoStyle.Render(c.BaseURL("/add"))); err != nil {
		return false, err
	}
	for {
		answer, err := setupAnswer(in, out, "Did the matching URL appear? [YES/retry/skip] ")
		if errors.Is(err, io.EOF) {
			answer = "skip"
		} else if err != nil {
			return false, err
		}
		switch strings.ToLower(answer) {
		case "", "yes", "y":
			_, err := fmt.Fprintln(out, cliSuccessStyle.Render("First search confirmed."))
			return true, err
		case "skip", "no", "n":
			_, err := fmt.Fprintln(out, pending)
			return false, err
		case "retry", "r":
			if _, err := fmt.Fprint(out, retry); err != nil {
				return false, err
			}
		default:
			if _, err := fmt.Fprintln(out, cliErrorStyle.Render("Enter yes, retry, or skip.")); err != nil {
				return false, err
			}
		}
	}
}

func setupSemanticSearch(ctx context.Context, in *bufio.Reader, out io.Writer, c *config.Config) error {
	status := cliInfoStyle.Render("disabled")
	if c.SemanticSearch.Enable {
		status = cliSuccessStyle.Render("enabled")
	}
	if _, err := fmt.Fprintf(out, "\nSemantic search is %s in the current configuration. Review it in Instance settings at %s\n", status, cliInfoStyle.Render(c.BaseURL("/settings"))); err != nil {
		return err
	}
	test, err := confirmSetup(in, out, "Test an embedding service now?", false)
	if err != nil || !test {
		return err
	}
	storage := "a separate vectors.sqlite3 file next to the server's SQLite database"
	if backend, _ := c.DatabaseConnection(); backend == config.Psql {
		storage = "the configured PostgreSQL database"
	}
	if _, err := fmt.Fprintf(out, `When semantic search is enabled, Nogon sends document text, searchable metadata, and search queries to the embedding service.
A loopback endpoint uses a service on the Nogon server host. A hosted endpoint receives that content outside the server.
Nogon stores the resulting vectors in %s.
This probe runs on the computer running setup. Once enabled, the server contacts the service from its own host.
`, storage); err != nil {
		return err
	}
	candidate := *c
	if err := promptSetupEmbedding(in, out, &candidate.SemanticSearch); err != nil {
		if errors.Is(err, io.EOF) {
			_, err := fmt.Fprintln(out, cliInfoStyle.Render("Embedding probe skipped."))
			return err
		}
		return err
	}
	if err := candidate.Validate(); err != nil {
		return reportSetupEmbeddingValidation(out, err)
	}
	probe := &candidate.SemanticSearch
	if err := setupEmbeddingCredentials(in, out, probe, c.SemanticSearch); err != nil {
		return err
	}
	if err := probe.Validate(); err != nil {
		return reportSetupEmbeddingValidation(out, err)
	}
	sample := "a fixed sample phrase"
	if probe.APIKey != "" || len(probe.Headers) > 0 {
		sample += " and the selected credentials"
	}
	if _, err := fmt.Fprintf(out, "The probe will send %s to %s.\n", sample, cliInfoStyle.Render(setupEmbeddingAddress(probe.EmbeddingEndpoint))); err != nil {
		return err
	}
	send, err := confirmSetup(in, out, "Send the probe now?", false)
	if err != nil {
		return err
	}
	if !send {
		_, err := fmt.Fprintln(out, cliInfoStyle.Render("Embedding probe skipped."))
		return err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := vectorstore.NewEmbedder(probe).Probe(probeCtx, "Nogon embedding connection test."); err != nil {
		_, err := fmt.Fprintln(out, cliErrorStyle.Render(setupEmbeddingProbeError(err)))
		return err
	}
	if _, err := fmt.Fprintln(out, cliSuccessStyle.Render(fmt.Sprintf("Embedding probe passed with %d dimensions.", probe.Dimensions))); err != nil {
		return err
	}
	return showSetupEmbeddingSettings(out, c, probe)
}

func promptSetupEmbedding(in *bufio.Reader, out io.Writer, probe *config.SemanticSearch) error {
	probe.Enable = true
	probe.APIKey = ""
	probe.Headers = map[string]string{}
	endpoint, err := setupAnswer(in, out, fmt.Sprintf("Embedding endpoint [%s] ", cliInfoStyle.Render(setupEmbeddingAddress(probe.EmbeddingEndpoint))))
	if err != nil {
		return err
	}
	if endpoint != "" {
		probe.EmbeddingEndpoint = endpoint
	}
	model, err := setupAnswer(in, out, fmt.Sprintf("Embedding model [%s] ", cliInfoStyle.Render(strconv.Quote(probe.EmbeddingModel))))
	if err != nil {
		return err
	}
	if model != "" {
		probe.EmbeddingModel = model
	}
	for {
		dimensions, err := setupAnswer(in, out, fmt.Sprintf("Expected embedding dimensions [%s] ", cliInfoStyle.Render(strconv.Itoa(probe.Dimensions))))
		if err != nil || dimensions == "" {
			return err
		}
		if n, err := strconv.Atoi(dimensions); err == nil && n > 0 {
			probe.Dimensions = n
			return nil
		}
		if _, err := fmt.Fprintln(out, cliErrorStyle.Render("Enter a positive number of dimensions.")); err != nil {
			return err
		}
	}
}

func setupEmbeddingAddress(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return "no valid endpoint configured"
	}
	hasQuery := u.RawQuery != "" || u.ForceQuery
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	if hasQuery {
		return u.String() + " (query parameters hidden)"
	}
	return u.String()
}

func setupEmbeddingCredentials(in *bufio.Reader, out io.Writer, probe *config.SemanticSearch, current config.SemanticSearch) error {
	if !setupSecureURL(probe.EmbeddingEndpoint) {
		_, err := fmt.Fprintln(out, "This probe can send the sample over HTTP. Use HTTPS to send credentials to a network endpoint.")
		return err
	}
	if probe.EmbeddingEndpoint == current.EmbeddingEndpoint && (current.APIKey != "" || len(current.Headers) > 0) {
		useSaved, err := confirmSetup(in, out, "Use the configured embedding credentials for this endpoint?", false)
		if err != nil {
			return err
		}
		if useSaved {
			probe.APIKey, probe.Headers = current.APIKey, current.Headers
			return nil
		}
	}
	useKey, err := confirmSetup(in, out, "Enter an API key for this probe?", false)
	if err != nil || !useKey {
		return err
	}
	probe.APIKey, err = promptPassword("Embedding API key [Enter to skip] ")
	if err != nil {
		return errors.New("embedding probe stopped while reading the API key")
	}
	return nil
}

func reportSetupEmbeddingValidation(out io.Writer, err error) error {
	message := "Check the embedding endpoint, model, and dimensions."
	if field, ok := errors.AsType[config.FieldError](err); ok && strings.HasPrefix(field.Path, "semantic_search.") {
		message = field.Error()
	}
	_, err = fmt.Fprintln(out, cliErrorStyle.Render("Embedding probe skipped."), message)
	return err
}

func setupEmbeddingProbeError(err error) string {
	if size, ok := errors.AsType[*vectorstore.DimensionMismatchError](err); ok {
		return fmt.Sprintf("Embedding dimension mismatch (expected %d, got %d). Check the model's output size.", size.Expected, size.Got)
	}
	if status, ok := errors.AsType[interface {
		error
		HTTPStatusCode() int
	}](err); ok {
		code := status.HTTPStatusCode()
		if code == http.StatusUnauthorized || code == http.StatusForbidden {
			return "Embedding service rejected authentication. Check the API key or configured credentials."
		}
		return fmt.Sprintf("Embedding service returned HTTP %d. Check the endpoint and model.", code)
	}
	if failure, ok := errors.AsType[net.Error](err); errors.Is(err, context.DeadlineExceeded) || (ok && failure.Timeout()) {
		return "Embedding probe timed out. Check that the service is running and the model is ready."
	}
	if errors.Is(err, context.Canceled) {
		return "Embedding probe canceled."
	}
	return "Embedding probe failed. Check the service address, TLS certificates, and model."
}

func showSetupEmbeddingSettings(out io.Writer, c *config.Config, probe *config.SemanticSearch) error {
	if _, err := fmt.Fprintf(out, `To apply the tested values, open Semantic search in Instance settings at %s
Enable semantic search and enter the tested endpoint, model %s, and %s dimensions. Enter credentials there if required.
Choose Save and apply, then review and confirm changes to the embedding destination.
`, cliInfoStyle.Render(c.BaseURL("/settings")), cliInfoStyle.Render(strconv.Quote(probe.EmbeddingModel)), cliInfoStyle.Render(strconv.Itoa(probe.Dimensions))); err != nil {
		return err
	}
	locked := false
	for _, path := range []string{"enable", "embedding_endpoint", "embedding_model", "dimensions", "api_key", "headers"} {
		path = "semantic_search." + path
		var message string
		switch source := c.Source(path); source.Kind {
		case "file":
			message = fmt.Sprintf("%s is managed in the main configuration at %s.", cliBoldStyle.Render(path), cliInfoStyle.Render(strconv.Quote(source.Name)))
		case "environment":
			message = fmt.Sprintf("%s is managed by %s.", cliBoldStyle.Render(path), cliInfoStyle.Render(source.Name))
		}
		if message != "" {
			locked = true
			if _, err := fmt.Fprintln(out, message); err != nil {
				return err
			}
		}
	}
	if locked {
		if _, err := fmt.Fprintln(out, "Update locked settings in their source, then reload or restart Nogon. See https://nogon.eu/docs/configuration#semantic-search"); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(out, "After enabling semantic search or changing the endpoint, model, dimensions, or document chunk settings, run nogon reindex to build embeddings for existing documents. In the search Actions menu, turn on Use semantic search.")
	return err
}

func setupAnswer(in *bufio.Reader, out io.Writer, prompt string) (string, error) {
	if _, err := fmt.Fprint(out, cliBoldStyle.Render(prompt)); err != nil {
		return "", err
	}
	line, err := in.ReadString('\n')
	return strings.TrimSpace(line), err
}

func confirmSetup(in *bufio.Reader, out io.Writer, question string, defaultYes bool) (bool, error) {
	choices := " [y/N] "
	if defaultYes {
		choices = " [Y/n] "
	}
	for {
		answer, err := setupAnswer(in, out, question+choices)
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		switch strings.ToLower(answer) {
		case "":
			return defaultYes, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		if _, err := fmt.Fprintln(out, cliErrorStyle.Render("Enter yes or no.")); err != nil {
			return false, err
		}
	}
}

func cancelSetup(out io.Writer) error {
	_, err := fmt.Fprintln(out, cliInfoStyle.Render("Setup canceled."), "No configuration was written.")
	return err
}
