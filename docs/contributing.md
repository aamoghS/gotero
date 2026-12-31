---
---

# Contributing

Report bugs and ask for features on the [issue tracker](https://github.com/aamoghS/gotero/issues).

## Repository layout

The root folder is the package `gotero`, which is the public API.

| Path | Contents |
| --- | --- |
| `items.go`, `collections.go`, `searches.go`, `tags.go`, `settings.go`, `fulltext.go`, `groups.go`, `schema.go` | One file for each resource |
| `client.go` | The `Client` and its options |
| `transport.go` | Sending requests, with credentials, backoff, and retries |
| `list.go` | Lists and pagination |
| `params.go` | Query parameters |
| `write.go` | Code that the writes share |
| `types.go` | Item and collection types, and the values they share |
| `errors.go` | Sentinel errors and `APIError` |
| `export.go` | File downloads and the collection export |
| `upload.go` | Attachment uploads |
| `local.go` | Zotero desktop authorization |
| `doc.go` | The package documentation |
| `internal/filestore` | Safe writes to disk, the manifest, and file names |
| `internal/secret` | API key redaction |
| `internal/jsonobj` | JSON that keeps unknown fields |
| `cmd/gotero` | The command line tool |
| `docs` | This documentation |

Exported code stays in the root folder because the folder is the import path, `github.com/aamoghS/gotero/v3`. Exported code that moves to a subfolder gets a different import path, and programs that use it stop compiling. Code under `internal` cannot be imported from outside the module.

## Run the checks

You need Go 1.27 or later. CI runs these commands on every pull request and on every push to `master`.

```sh
go build ./...
go test -race -count=1 ./...
gofmt -l .
go vet ./...
go mod tidy -diff
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
```

`gofmt -l .` must print nothing. CI runs the build and the tests on Linux, macOS, and Windows.

## Edit the documentation

GitHub Pages builds the pages in `docs`. Link between pages with relative `.md` links. Keep the empty front matter at the top of this file: Jekyll skips a file named `contributing.md` without it. Do not put two opening braces, or an opening brace and a percent sign, next to each other. Jekyll reads them as template tags, even inside code blocks.

## Releasing

Push a tag named `v3.x.y` on `master`. The release workflow does these steps.

1. Checks that the tagged commit is on `master`, and runs the tests.
2. Builds the command line binaries for Linux, macOS, and Windows on amd64 and arm64, with checksums and build provenance.
3. Creates the GitHub release with generated notes.
4. Asks proxy.golang.org to index the version.

[Documentation index](index.md)
