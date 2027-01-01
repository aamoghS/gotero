<img src="docs/public/favicon.svg" width="96" alt="">

# gotero

[![Go Reference](https://pkg.go.dev/badge/github.com/aamoghS/gotero/v3.svg)](https://pkg.go.dev/github.com/aamoghS/gotero/v3)

A Go client for the [Zotero Web API v3](https://www.zotero.org/support/dev/web_api/v3/start), plus a command line tool that lists, uploads and exports.

- Reads items, collections, tags, searches, groups, full text and the item schema.
- Writes items, collections, searches, tags and attachments in chunks of 50, and library settings in one request. Updates, replaces and deletes are checked against versions.
- Conditional reads that return `ErrNotModified` when nothing changed.
- User and group libraries, and the local API of Zotero desktop (writes need Zotero 10 or later).
- Pagination, `Backoff` and `Retry-After` handling, and typed errors.
- Standard library only.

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

Import `github.com/aamoghS/gotero/v3`. It re-exports the package in the `zotero` folder, where the methods are documented.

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

## Command line

```sh
export ZOTERO_API_KEY=...
export ZOTERO_GROUP_ID=123456      # or ZOTERO_USER_ID

gotero items -q ocean -limit 50
gotero export -output-dir ./pdfs "Thesis"
```

- `gotero login` signs you in through the browser and remembers the API key.
- `gotero publications sync` finds your papers and adds them to My Publications, which is public.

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
- [Contributing](https://aamoghs.github.io/gotero/contributing.html)
- [Package reference on pkg.go.dev](https://pkg.go.dev/github.com/aamoghS/gotero/v3/zotero)

## License

MIT. See [LICENSE](LICENSE).

The icon is based on the Go gopher by [Renee French](https://reneefrench.blogspot.com/), licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).
