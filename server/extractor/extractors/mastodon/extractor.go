// SPDX-License-Identifier: AGPL-3.0-or-later

package mastodon

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/server/extractor/sdk"
	"github.com/asciimoo/nogon/server/extractor/urlutil"
	"github.com/asciimoo/nogon/server/sanitizer"

	"github.com/PuerkitoBio/goquery"
	"github.com/rs/zerolog/log"
)

const maxToots = 40

type MastodonExtractor struct {
	cfg *sdk.Config
}

func (e *MastodonExtractor) Name() string {
	return "Mastodon"
}

func (e *MastodonExtractor) Description() string {
	return "Extracts toots as individual documents from Mastodon websites."
}

func (e *MastodonExtractor) Capabilities() sdk.Capabilities {
	return sdk.Capabilities{Extract: true, Preview: true}
}

func maxTootsSchema() config.SettingSchema {
	return config.SettingSchema{
		Unit:        "toots",
		Type:        "integer",
		Control:     "number",
		Collection:  "none",
		Sensitivity: "none",
		Min:         new(1),
		Max:         new(maxToots),
	}
}

func (e *MastodonExtractor) OptionMetadata() []sdk.OptionMetadata {
	return []sdk.OptionMetadata{{
		Key:         "max_toots",
		Label:       "Maximum toots per page",
		Description: "Extract up to this many toots in the order they appear on the page.",
		Default:     maxToots,
		Effect:      "runtime",
		Schema:      maxTootsSchema(),
	}}
}

func defaultConfig() *sdk.Config {
	return &sdk.Config{Enable: true, Options: map[string]any{"max_toots": maxToots}}
}

func (e *MastodonExtractor) GetConfig() *sdk.Config {
	if e.cfg == nil {
		return defaultConfig()
	}
	return e.cfg
}

func (e *MastodonExtractor) SetConfig(c *sdk.Config) error {
	cfg := defaultConfig()
	cfg.Enable = c.Enable
	for key, value := range c.Options {
		if key != "max_toots" {
			return fmt.Errorf("unknown option %q", key)
		}
		limit, message := maxTootsSchema().ValidateValue(value)
		if message != "" {
			return config.FieldError{Path: "extractors.mastodon.options.max_toots", Code: "invalid_value", Message: message}
		}
		cfg.Options[key] = limit
	}
	e.cfg = cfg
	return nil
}

func (e *MastodonExtractor) Match(d *sdk.Document) bool {
	if strings.Contains(d.HTML, `"repository":"mastodon/mastodon"`) {
		return true
	}
	if d.Metadata != nil && d.Metadata["type"] == "toot" {
		return true
	}
	return false
}

func (e *MastodonExtractor) Extract(d *sdk.Document) sdk.ExtractResult {
	if d.Metadata != nil && d.Metadata["type"] == "toot" {
		return sdk.Extracted()
	}
	d.SkipIndexing = true
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(d.HTML))
	if err != nil {
		return sdk.ExtractFallback(nil)
	}
	statuses := doc.Find(".status, .detailed-status")
	if statuses.Length() == 0 {
		return sdk.Extracted()
	}

	pu, err := url.Parse(d.URL)
	if err != nil {
		return sdk.ExtractFallback(nil)
	}

	remaining := e.GetConfig().Options["max_toots"].(int)
	for _, s := range statuses.EachIter() {
		u, exists := s.Find(".status__relative-time, .detailed-status__datetime").First().Attr("href")
		if !exists || strings.TrimSpace(u) == "" {
			log.Debug().Msg("Failed to find URL for toot")
			continue
		}
		c := s.Find(".status__content")
		urlutil.RewriteURLs(c, pu)
		h, err := c.Html()
		if err != nil {
			log.Debug().Msg("Failed to extract HTML for toot")
			continue
		}
		// Keep the supplied permalink: status IDs are local to each instance,
		// and an account's domain may differ from its server's hostname.
		td := &sdk.Document{
			URL:    urlutil.ResolveURL(pu, u),
			Title:  "Mastodon toot: " + s.Find(".display-name").Text(),
			Text:   c.Text(),
			HTML:   h,
			UserID: d.UserID,
			Metadata: map[string]any{
				"type": "toot",
			},
		}
		d.ExtraDocuments = append(d.ExtraDocuments, td)
		remaining--
		if remaining == 0 {
			break
		}
	}

	return sdk.Extracted()
}

func (e *MastodonExtractor) Preview(d *sdk.Document) sdk.PreviewResult {
	// TODO enhance the toot preview
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(d.HTML))
	if err != nil {
		return sdk.PreviewFallback(err)
	}

	var b strings.Builder

	// --- Title -----------------------------------------------------------
	if title := strings.TrimSpace(doc.Find("h1").First().Text()); title != "" {
		fmt.Fprintf(&b, "<h2>%s</h2>\n", title)
	}
	b.WriteString(d.HTML)

	// Always sanitize HTML before returning it to strip scripts, event
	// handlers, and other potentially unsafe markup.
	return sdk.Previewed(sdk.PreviewResponse{
		Content: sanitizer.SanitizeHTML(b.String()),
	})
}
