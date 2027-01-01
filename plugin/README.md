# gotero for Zotero

A Zotero plugin that finds your papers on ORCID and on your own web page, and adds them to My Publications. It works in Zotero 10 and 11.

My Publications is public on your zotero.org profile.

## Install

1. Download `gotero.xpi` from the [latest release](https://github.com/aamoghS/gotero/releases/latest).
2. In Zotero, open Tools, then Plugins.
3. Open the gear menu, choose Install Plugin From File, and pick `gotero.xpi`.

## Use

1. Open the Zotero settings and choose gotero.
2. Enter your ORCID iD, or press Find me. You can also enter the address of your publications page and your family name.
3. Press Sync now, or choose Tools, then Sync my publications. The first sync lists what it found and asks before adding.
4. Turn on Sync automatically if you want.

The [plugin page](../docs/plugin.md) has the details.

## Build

You need Bun and a git checkout.

```sh
bun test
bun build.js
```

`bun build.js` writes `dist/gotero.xpi` and `dist/updates.json`. The same source gives the same bytes.

The icon is based on the Go gopher by Renee French, licensed under CC BY 4.0.
