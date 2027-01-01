<img src="docs/public/favicon.svg" width="96" alt="">

# gotero

[![CI](https://github.com/aamoghS/gotero/actions/workflows/ci.yml/badge.svg)](https://github.com/aamoghS/gotero/actions/workflows/ci.yml)
[![Coverage Status](https://coveralls.io/repos/github/aamoghS/gotero/badge.svg?branch=master)](https://coveralls.io/github/aamoghS/gotero?branch=master)
[![Go Reference](https://pkg.go.dev/badge/github.com/aamoghS/gotero/v3.svg)](https://pkg.go.dev/github.com/aamoghS/gotero/v3)
[![Go Version](https://img.shields.io/github/go-mod/go-version/aamoghS/gotero)](https://github.com/aamoghS/gotero/blob/master/go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Go client for the [Zotero Web API v3](https://www.zotero.org/support/dev/web_api/v3/start): read and write libraries from Go, with a CLI for listing, upload, and PDF export.

## Quick start

```sh
go get github.com/aamoghS/gotero/v3
```

```go
c, err := gotero.New(gotero.Library{Type: gotero.UserLibrary, ID: os.Getenv("ZOTERO_USER_ID")}, os.Getenv("ZOTERO_API_KEY"))
page, err := c.Top(&gotero.Params{Limit: 10}).Page(ctx) // check err after each call
fmt.Println(page.Items[0].Data.Title)
```

Create a key on the [Zotero API keys page](https://www.zotero.org/settings/keys). The same page shows your numeric user ID. For a group library, use `gotero.GroupLibrary` and the group ID.

## Features

- Read items, collections, tags, searches, groups, full text, and the item schema.
- Write items, collections, searches, tags, and attachments in chunks of 50; write library settings in one request. Updates, replaces, and deletes check versions.
- Conditional reads that return `ErrNotModified` when nothing changed.
- User and group libraries, plus the Zotero desktop local API (writes need Zotero 10 or later).
- Pagination, `Backoff` and `Retry-After` handling, and typed errors.
- Standard library only. A command line tool and a Zotero plugin ship in the same repository.

## Command line

```sh
export ZOTERO_API_KEY=...
export ZOTERO_GROUP_ID=123456      # or ZOTERO_USER_ID

gotero items -q ocean -limit 50
gotero export -output-dir ./pdfs "Thesis"
```

Install a release binary and run `gotero login`, or `go install github.com/aamoghS/gotero/v3/cmd/gotero@latest`. See the [CLI docs](https://aamoghs.github.io/gotero/cli.html).

## Go, Python, and JavaScript

[pyzotero](https://github.com/urschrei/pyzotero) is the usual Python client. [zotero-api-client](https://github.com/tnajdek/zotero-api-client) is the usual JavaScript client. Use gotero when the program is written in Go: it talks to the same Web API v3, returns typed `Item` and `Collection` values, and needs no third-party Go modules.

## Install

The library needs Go 1.27.

```sh
go get github.com/aamoghS/gotero/v3
```

To install the command, download the file for your system from the [latest release](https://github.com/aamoghS/gotero/releases/latest), unpack it, and run `gotero login` in that folder (`.\gotero login` in PowerShell, `./gotero login` on macOS and Linux). Your browser opens zotero.org, where you approve access. You need no API key and no Go.

With Go you can build it instead. This build asks you to paste an API key, and opens the page that makes one.

```sh
go install github.com/aamoghS/gotero/v3/cmd/gotero@latest
```

## Library

Import `github.com/aamoghS/gotero/v3`. It re-exports the package in the `zotero` folder, where the methods are documented. Runnable examples are on [pkg.go.dev](https://pkg.go.dev/github.com/aamoghS/gotero/v3).

```go
ctx := context.Background()
c, err := gotero.New(gotero.Library{Type: gotero.GroupLibrary, ID: "123456"}, os.Getenv("ZOTERO_API_KEY"))
if err != nil {
	log.Fatal(err)
}
for item, err := range c.Top(&gotero.Params{Tag: []string{"to-read"}}).All(ctx) {
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(item.Data.Title)
}
```

## Zotero plugin

Finds your papers and adds them to My Publications from inside Zotero, with no terminal. Download `gotero.xpi` from the [latest release](https://github.com/aamoghS/gotero/releases/latest), then see [how to install it](https://aamoghs.github.io/gotero/plugin.html).

## Documentation

- [Documentation home](https://aamoghs.github.io/gotero/)
- [Getting started](https://aamoghs.github.io/gotero/getting-started.html)
- [Reading a library](https://aamoghs.github.io/gotero/reading.html)
- [Writing to a library](https://aamoghs.github.io/gotero/writing.html)
- [Files](https://aamoghs.github.io/gotero/files.html)
- [Zotero desktop local API](https://aamoghs.github.io/gotero/local-api.html)
- [Errors](https://aamoghs.github.io/gotero/errors.html)
- [Command line tool](https://aamoghs.github.io/gotero/cli.html)
- [My Publications](https://aamoghs.github.io/gotero/publications.html)
- [Zotero plugin](https://aamoghs.github.io/gotero/plugin.html)
- [Contributing](https://github.com/aamoghS/gotero/blob/master/CONTRIBUTING.md)
- [Package reference on pkg.go.dev](https://pkg.go.dev/github.com/aamoghS/gotero/v3)

## Contributing

Bug reports and pull requests are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) for the layout, the checks CI runs, and how to edit the docs. Coverage is reported on [Coveralls](https://coveralls.io/github/aamoghS/gotero).

## License

MIT. See [LICENSE](LICENSE).

The icon is based on the Go gopher by [Renee French](https://reneefrench.blogspot.com/), licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).
