// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/asciimoo/nogon/config"

	"github.com/gorilla/websocket"
	"golang.org/x/net/idna"
)

func cliOrigin(origin string) bool {
	return origin == "nogon://" || origin == "hister://"
}

// A browser can omit Origin on GET. In that case the hostname must still
// identify this server. Port mappings do not change the DNS name.
func trustedDestination(cfg *config.Config, r *http.Request) bool {
	if r.Host != "" && strings.EqualFold(r.Host, cfg.Host()) {
		return true
	}
	base, err := url.Parse(cfg.Server.BaseURL)
	if err != nil {
		return false
	}
	if _, ok := matchingHost(r.Host, base); ok {
		return true
	}
	// A reverse proxy may replace Host but preserve the browser's Origin.
	origins := r.Header.Values("Origin")
	return len(origins) == 1 && trustedWebOrigin(base, origins[0], websocket.IsWebSocketUpgrade(r))
}

// Only an explicit token can authenticate a native client on another host.
// Cookies, browser metadata and proxy identities must keep their usual checks.
func nativeTokenRequest(c *webContext) bool {
	r := c.Request
	h := r.Header
	origins := h.Values("Origin")
	if len(origins) != 0 && (len(origins) != 1 || !cliOrigin(origins[0])) {
		return false
	}
	return !hasBrowserContext(h) && !websocket.IsWebSocketUpgrade(r) &&
		h.Get(c.Config.Server.ProxyAuthHeader) == ""
}

func matchingHost(host string, base *url.URL) (*url.URL, bool) {
	actual, err := url.Parse("//" + host)
	if err != nil || actual.Host != host || host == "" || strings.HasSuffix(host, ":") {
		return nil, false
	}
	got, want := actual.Hostname(), base.Hostname()
	if strings.EqualFold(got, want) {
		return actual, true
	}
	loopback := func(name string) bool {
		return strings.EqualFold(name, "localhost") || name == "127.0.0.1"
	}
	if loopback(got) && loopback(want) {
		return actual, true
	}
	// Browsers serialize internationalized hostnames as ASCII.
	ascii, err := idna.Lookup.ToASCII(want)
	return actual, err == nil && strings.EqualFold(got, ascii)
}

func trustedWebOrigin(base *url.URL, origin string, socket bool) bool {
	host, ok := strings.CutPrefix(origin, base.Scheme+"://")
	if !ok {
		return false
	}
	if socket {
		// The terminal client sends the full base URL, including its prefix.
		host = strings.TrimSuffix(host, base.EscapedPath())
	}
	actual, ok := matchingHost(host, base)
	if !ok {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if base.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return port(actual) == port(base)
}

func validSearchOrigin(cfg *config.Config, r *http.Request, allowMissing bool) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return allowMissing
	}
	if len(origins) != 1 {
		return false
	}
	if cliOrigin(origins[0]) {
		return true
	}
	base, err := url.Parse(cfg.Server.BaseURL)
	return err == nil && trustedWebOrigin(base, origins[0], websocket.IsWebSocketUpgrade(r))
}
