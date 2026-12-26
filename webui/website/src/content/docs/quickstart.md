---
date: '2026-02-21T16:18:00+01:00'
draft: false
title: 'Quickstart'
description: 'Start a local Nogon server, connect a browser extension, and search your first indexed pages.'
---

<script>
import screenshot from "#lib/assets/landing_screenshot.png";
</script>

First [install the Nogon binary](installing). You can use guided setup or start the server with the defaults below.

## Guided Setup

On the computer that will host Nogon, open a terminal and run `nogon setup`. Choose a data directory and personal or shared access, then review the configuration before saving. For shared access, have an HTTPS address and a reverse proxy ready. Follow the prompt to create the first administrator while Nogon is stopped. See [Server Setup](server-setup#guided-shared-setup).

Press Enter to accept the default shown in brackets. When several answers are listed, the default is capitalized. Review the configuration before accepting the save prompt.

Start Nogon in another terminal using the command setup displays. If it asks for `--config`, pass the config file path shown in the summary. Return to setup to check the connection, then connect your browser extension and save a page you choose. You can also use **Add a page** in Nogon and enter a URL and title. Search for a distinctive phrase from the saved page or title and confirm that the matching URL appears.

You can skip the optional semantic search probe. If you stop the walkthrough, run `nogon setup` again with the same config to pick up the access and search checks. See [Guided Setup in the Terminal Client](terminal-client#guided-setup).

## Running the Server

Open a terminal, and start the server:

```bash
./nogon listen
```

On Windows, run `.\nogon.exe listen` in PowerShell instead.

If installed through a package manager, use `nogon listen` or `hister listen`, depending on the command your package provides.

The server will start on http://127.0.0.1:4433 and thus be accessible only from the same machine.
This is perfect for personal use on a single computer.

Just make sure not to close the terminal that the above command was run on, as doing so will shut down the server.
(The server can also be closed normally by pressing <kbd>Ctrl</kbd>+<kbd>C</kbd>.)
It is fine to close and/or reopen the server at any time, but it **must** be running for the clients to be able to index any pages; you will get errors otherwise.

More advanced setups are described in the "Advanced Server Setup" documentation.
To change storage, logging, interface, database, or authentication settings, review the [`app`](configuration#app-section) and [`server`](configuration#server-section) configuration sections.

## Installing a Browser Extension

Connect your browser to start saving pages you visit.

- **Chrome**: [Install from Chrome Web Store](https://chromewebstore.google.com/detail/nogon/cciilamhchpmbdnniabclekddabkifhb)
- **Firefox**: [Install from Firefox Add-ons](https://addons.mozilla.org/en-US/firefox/addon/nogon/) (also available on Firefox Mobile!)
- **Safari** uses the [Nogon userscript](browser-extension#safari) to save pages automatically after setup.

To choose which pages you save, open the Nogon extension popup and turn off **Automatic indexing**. Choose **Index this page now** to save the current page while automatic indexing is off.

To keep automatic indexing on but skip a particular site, open the popup on that site and choose **This Domain** under **Disable indexing**.

The extension defaults to `http://127.0.0.1:4433`. Change the server URL if Nogon runs elsewhere.

To search Nogon from your browser's address bar, add your Nogon instance as a custom search engine in the browser settings.

Note that the browser extensions _do not_ access the network except for downloading the page's favicon while collecting page data.
In particular, they will never make requests to any site you are visiting (they only look at what the browser itself has loaded), and thus they are completely transparent to the indexed websites.

## Accessing the Web Interface

Type <http://localhost:4433> (or, equivalently, `http://127.0.0.1:4433`) into your browser's address bar, and you will access Nogon's interface.
There, you can perform searches, add indexing rules... feel free to look around!

If JavaScript is unavailable, the home page automatically shows the basic search form. You can also add `/basic` to your Nogon address to use it at any time. Web results open directly. File results show their paths and excerpts only. To sign in on a private instance, allow cookies for your Nogon site.

To find your first page:

1. With the server running and the extension enabled, visit a page you want to keep. If you turned off automatic indexing, choose **Index this page now** in the popup or **Save this page to Nogon** in Tampermonkey for Safari.
2. Open Nogon at <http://127.0.0.1:4433> and refresh to check that the indexed page count has increased.
3. Search for a few distinctive words from the page. Open the matching result or its stored preview.

<img src={screenshot} alt="Screenshot of Nogon's landing page" />

With automatic indexing on, the number of indexed pages should increase as you visit new pages on sites you allow.
(Just refresh the page to update it.)
If the number fails to increase, check that your browser extension is installed, enabled, and configured to the right URL.

If you can't access the Web interface at all, check that [the server is running](#running-the-server).

## Next Steps

- [Create a config file to customize Nogon](configuration#creating-a-config-file)
- [Import browser history, browser bookmarks, files, or content from reading services](import)
- [Index local directories](configuration#local-directory-indexing)
- [Enable semantic search](configuration#semantic-search)
- In the Web interface, set up ignoring and priority rules, as well as keyword aliases for efficient searching
- Explore the [Nogon query language](query-language)
- Configure [web hotkeys](configuration#hotkeysweb-section) and review the [sensitive content patterns](configuration#sensitive_content_patterns-section)
