---
date: '2026-12-27T08:00:00+01:00'
draft: false
title: 'Nogon Now Works in Safari'
description: 'Use the Nogon userscript to save pages from Safari on your Mac, iPhone, or iPad and search them on your own server.'
---

Official Safari support in Nogon starts with a userscript that runs in
[Tampermonkey][tampermonkey-safari] on Mac, iPhone, and iPad. We can build,
publish, and maintain it entirely outside the Apple developer ecosystem.
That makes life easier for those of us who develop on Linux.

## Save your first Safari page

Install [Tampermonkey for Safari][tampermonkey-safari] and enable it in Safari.
Give it access to the sites you want to save, then install the Nogon userscript from the
[Safari setup guide](/docs/browser-extension#safari).

Open the Extensions menu in Safari, select Tampermonkey, and choose **Configure Nogon**.
Enter the full address of your Nogon server, including any port or path prefix.
If your server requires authentication, enter your Nogon access token. Approve
the connection if Tampermonkey asks.

Use an address you can open from the device you are setting up. If Nogon runs
on your Mac, use the address you would open to reach it from Safari on your iPhone.

Now open a page you want to keep. Automatic capture starts with your next page
load and saves HTML or plain text pages when you view the tab. Open Nogon and
search for a few words from the page to check that it made it into your index.

## Choose what gets saved

Before an automatic save, the userscript checks your Nogon allow and skip
rules. You can use those rules to collect pages from the documentation sites
you read regularly while leaving out specific sections. If the script cannot
check the rules, it skips the automatic save. You can edit your rules from the
**Rules** page in Nogon. See the [rules guide](/docs/rules) for examples.

To pick pages one at a time, choose **Toggle automatic capture**
in Tampermonkey. Then use **Save this page to Nogon** whenever you find something
worth keeping. The same command lets you save the current content when a page
changes after it loads.

## Bring over older Safari history

Capture starts after setup. To add pages you visited earlier on a Mac, use
the separate Safari history import:

```bash
nogon import browser safari
```

The import reads URLs from Safari history and fetches the pages from those
addresses. The terminal running the import needs Full Disk Access to read
the history database. See the [Safari import guide](/docs/import#safari)
for the steps.

[tampermonkey-safari]: https://www.tampermonkey.net/?browser=safari
