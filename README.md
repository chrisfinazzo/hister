# Nogon

**Your own search engine**

[Nogon was formerly known as Hister](https://nogon.eu/posts/hister-is-now-nogon)

Nogon is a private search engine for the pages you visit and the files you keep. It indexes their full contents so you can find information again from the web interface, terminal, or an AI assistant connected through MCP.

[Try the demo](https://demo.nogon.eu/) · [Download Nogon](https://github.com/asciimoo/nogon/releases/latest) · [Read the quickstart](https://nogon.eu/docs/quickstart) · [Documentation](https://nogon.eu/docs) · [Support the development](https://nogon.eu/support)

![Nogon web interface](webui/website/src/lib/assets/screenshot.png)

## Quickstart

For guided setup, run `nogon setup` in a terminal on the computer that will host Nogon. Setup helps you choose where to store data, configure personal or shared access, and verify your first search. See the [guided setup walkthrough](https://nogon.eu/docs/quickstart#guided-setup).

To start a local server with the defaults, follow these steps.

1. Download the binary for your platform from the [latest release](https://github.com/asciimoo/nogon/releases/latest), then rename it to `nogon` (`nogon.exe` on Windows).

2. On Linux or macOS, make it executable:

   ```bash
   chmod +x nogon
   ```

3. Start Nogon on Linux or macOS:

   ```bash
   ./nogon listen
   ```

   On Windows, run `.\nogon.exe listen` in PowerShell.

   Keep this terminal open while using Nogon. The server must be running to index pages and search them.

4. Open <http://127.0.0.1:4433> and follow the setup for your browser in the [support table](#browser-support).

5. With automatic capture enabled, visit a web page, then return to Nogon and search for a phrase from that page to find your first indexed result.

No configuration is required for a local personal setup. See the [complete quickstart](https://nogon.eu/docs/quickstart) to choose what Nogon indexes.

To search existing files, [index local directories](https://nogon.eu/docs/configuration#local-directory-indexing) or [import files](https://nogon.eu/docs/import#importing-files).

Alternative installation methods include Homebrew (`brew install nogon`), Docker, and Nix. See the [installation guide](https://nogon.eu/docs/installing) for instructions.

## Browser support

| Browser                    | Save pages as you browse                                                                                      | Import history                               | Import bookmarks |
| -------------------------- | ------------------------------------------------------------------------------------------------------------- | -------------------------------------------- | ---------------- |
| Firefox                    | [Firefox extension](https://addons.mozilla.org/en-US/firefox/addon/nogon/), including Android                 | Yes                                          | Yes              |
| Chrome, Chromium, and Edge | [Chrome Web Store extension](https://chromewebstore.google.com/detail/nogon/cciilamhchpmbdnniabclekddabkifhb) | Yes                                          | Yes              |
| Safari                     | [Nogon userscript in Tampermonkey](https://nogon.eu/docs/browser-extension#safari) on Mac, iPhone, and iPad   | [macOS](https://nogon.eu/docs/import#safari) | No               |
| qutebrowser                | [Nogon companion](https://nogon.eu/docs/browser-extension#qutebrowser)                                        | No                                           | No               |
| Ladybird                   | No                                                                                                            | Yes                                          | Yes              |

Imports read existing desktop browser data. See the [history import guide](https://nogon.eu/docs/import#importing-browser-history) and [bookmark import guide](https://nogon.eu/docs/import#importing-browser-bookmarks) for commands and supported browser variants.

## Features

- **Privacy focused**: No telemetry or mandatory cloud service. Run Nogon locally or on infrastructure you control.
- **Full text indexing**: Search the actual contents of visited pages and local files, not only titles and URLs.
- **Automatic browser indexing**: Save newly visited pages from a [supported browser](#browser-support).
- **Powerful queries**: Use field filters, phrases, wildcards, negation, aliases, and result priorities.
- **Optional semantic search**: Find documents by meaning through an embeddings endpoint you configure.
- **Crawler and browser import**: Index websites or bring in existing browser history and bookmarks.
- **Web, terminal, and MCP clients**: Search from the browser, TUI, command line, or an AI assistant.
- **Multi user support**: Keep each user's documents and search results separate on a shared server.

![Nogon terminal interface](webui/website/src/lib/assets/demo.gif)

## Privacy

By default, Nogon has no telemetry and no cloud sync. The browser extension sends indexed page content only to the Nogon server you configure, apart from downloading page favicons. The server stores documents and search indexes on that server.

Optional semantic search sends document text to the embeddings endpoint you choose. Review the [privacy overview](https://nogon.eu/docs/intro#privacy) and [semantic search configuration](https://nogon.eu/docs/configuration#semantic-search) before enabling remote integrations.

<a id="why-hister"></a>

## Why Nogon?

Unlike traditional search engines, Nogon builds a personal search index from the web pages and files you choose to keep. Your content stays on your Nogon server, making it useful for finding information you've already encountered without relying on a third-party search provider.

## Development

Requirements are Go 1.26, npm, and a C compiler for CGO dependencies.

```bash
git clone https://github.com/asciimoo/nogon.git
cd nogon
./manage.sh build
```

To work on the web app with hot reload and automatic Go rebuilds:

```bash
npm run serve:app
```

This starts a Vite development server and the Go backend with automatic rebuilds through [air](https://github.com/air-verse/air).

## Community and contributing

Join us on IRCNet in `#hister` or on [Discord](https://discord.gg/beEyuHxRSs).

Read [CONTRIBUTING.md](CONTRIBUTING.md) before submitting a change. Bugs and suggestions belong in the [issue tracker](https://github.com/asciimoo/nogon/issues). For security reports, see [SECURITY.md](SECURITY.md).

## Sponsors

[![Uruky](webui/website/static/uruky.svg)](https://uruky.com/)

## License

[AGPLv3](LICENSE) or any later version
