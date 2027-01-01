# Contributing

Report bugs and ask for features on the [issue tracker](https://github.com/aamoghS/gotero/issues). Use the bug and feature templates when you open an issue.

The published notes for this repository also live at [aamoghs.github.io/gotero/contributing.html](https://aamoghs.github.io/gotero/contributing.html).

## Repository layout

The library is the package `zotero`, in the `zotero` folder. The root folder is the package `gotero`, which re-exports every exported name of `zotero`, so programs that import `github.com/aamoghS/gotero/v3` keep working.

| Path | Contents |
| --- | --- |
| `gotero.go` | The root package: its documentation and the re-exports of `zotero` |
| `zotero/items.go`, `zotero/collections.go`, `zotero/searches.go`, `zotero/tags.go`, `zotero/settings.go`, `zotero/fulltext.go`, `zotero/groups.go`, `zotero/schema.go` | One file for each resource |
| `zotero/client.go` | The `Client` and its options |
| `zotero/transport.go` | Sending requests, with credentials, backoff, and retries |
| `zotero/list.go` | Lists and pagination |
| `zotero/params.go` | Query parameters |
| `zotero/write.go` | Code that the writes share |
| `zotero/types.go` | Item and collection types, and the values they share |
| `zotero/errors.go` | Sentinel errors and `APIError` |
| `zotero/file.go` | Downloading the stored file of an attachment |
| `zotero/export.go` | The collection export |
| `zotero/upload.go` | Attachment uploads |
| `zotero/local.go` | The Zotero desktop local API: authorization, writes, and stored files |
| `zotero/apikey.go` | What an API key may access |
| `zotero/publications.go` | Syncing your papers into My Publications |
| `zotero/doc.go` | The documentation of package `zotero` |
| `example_test.go`, `zotero/example_test.go` | Runnable examples shown on pkg.go.dev |
| `internal/papers` | Finding papers on ORCID, doi.org and web pages |
| `internal/term` | Telling a terminal from a pipe, and hiding typed input |
| `internal/filestore` | Safe writes to disk, the manifest, and file names |
| `internal/retry` | The wait between attempts |
| `internal/secret` | API key redaction |
| `internal/jsonobj` | JSON that keeps unknown fields |
| `cmd/gotero` | The command line tool |
| `plugin` | The Zotero plugin, in JavaScript |
| `docs` | The documentation site |
| `docs/.vitepress` | The configuration and theme of the documentation site |

When you add an exported name to `zotero`, add it to `gotero.go` too. A test in the root folder fails until you do. Code under `internal` cannot be imported from outside the module.

Keep the library standard-library-only. Do not change the module path.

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

Coverage is measured across packages:

```sh
go test -race -count=1 -covermode=atomic -coverprofile=coverage.out -coverpkg=./... ./...
go tool cover -func=coverage.out
```

CI uploads that profile to [Coveralls](https://coveralls.io/github/aamoghS/gotero).

## Edit the documentation

The pages in `docs` are built with [VitePress](https://vitepress.dev). You need Bun 1.5.0.

```sh
cd docs
bun install
bun run dev
```

`bun run build` fails on a link to a missing page. A push to `master` publishes the site.

The Zotero plugin tests run with `bun test` in `plugin`.

## Icon

The icon is based on the Go gopher by [Renee French](https://reneefrench.blogspot.com/), licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).

## Releasing

Set `version` in `plugin/src/manifest.json`, then push a tag with the same number, such as `v3.x.y`, on `master`. The release workflow does these steps.

1. Checks that the tagged commit is on `master`, and runs the tests.
2. Builds the command line binaries for Linux, macOS, and Windows on amd64 and arm64, with checksums and build provenance.
3. Tests and builds the Zotero plugin.
4. Creates the GitHub release with generated notes.
5. Asks proxy.golang.org to index the version.
