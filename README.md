# gotero

A Go client for the [Zotero Web API v3](https://www.zotero.org/support/dev/web_api/v3/start), plus a command line tool that exports collections as PDFs.

- Reads items, collections, tags, searches, groups, full text and the item schema.
- Writes items, collections, searches, tags and attachments in chunks of 50, and library settings in one request, all with version checks.
- Conditional reads that return `ErrNotModified` when nothing changed.
- User and group libraries, and the local API of Zotero desktop (writes need Zotero 10 or later).
- Pagination, `Backoff` and `Retry-After` handling, and typed errors.
- Standard library only.

## Install

```sh
go get github.com/aamoghS/gotero/v3
```

The library needs Go 1.27. To install the command:

```sh
go install github.com/aamoghS/gotero/v3/cmd/gotero@latest
```

## Library

Build a client for one library. `apiKey` can be empty for public libraries.

```go
c, err := gotero.New(gotero.Library{Type: gotero.GroupLibrary, ID: "123456"}, apiKey)
```

Use `gotero.UserLibrary` for a personal library, and pass `gotero.WithLocal()` to read from Zotero desktop on `127.0.0.1:23119`. In local mode `File` and `Dump` open the file Zotero desktop points to on disk. Other options are `WithHTTPClient`, `WithBaseURL`, `WithMaxRetries`, `WithUserAgent`, `WithLogger` and `WithConcurrency`.

### Write through Zotero desktop

Zotero 10 and later accept writes on the local API. Turn on "Allow other applications on this computer to communicate with Zotero" under Settings, Advanced, then ask Zotero for a key once:

```go
local, err := gotero.New(gotero.Library{Type: gotero.UserLibrary}, "", gotero.WithLocal())
k, err := local.AuthorizeLocal(ctx, "my app") // Zotero shows Allow / Always Allow / Deny
c, err := gotero.New(gotero.Library{Type: gotero.UserLibrary}, "", gotero.WithLocalKey(k.Key))
res, err := c.CreateItems(ctx, items)
```

A key from Allow is single-use: the first successful write consumes it. Choose Always Allow (`k.Remember` is true) for anything that writes more than once, such as `UploadAttachments`. The client reads Zotero's `Zotero-Server-ID` once and sends it with every write. It sends the local key on writes only, and never sends the `apiKey` given to `New` in local mode, so a zotero.org key cannot reach whatever listens on the local port. `WithLocal()` alone stays read-only. A rejected key is `gotero.ErrUnauthorized`; ask again with `AuthorizeLocal`. Local object versions are Zotero's own and unrelated to zotero.org versions. Zotero answers `AuthorizeLocal` only once the user clicks, and the default transport gives up after a minute without a response.

### Read

Every list endpoint returns a lazy `List[T]`. Nothing is requested until you call a method on it.

```go
// One page, with the total from the Total-Results header.
page, err := c.Items(&gotero.Params{Q: "ocean", Limit: 25}).Page(ctx)

// Every item. Follows the pages for you and stops fetching when you break.
for item, err := range c.Top(&gotero.Params{Tag: []string{"to-read"}}).All(ctx) {
	if err != nil {
		return err
	}
	fmt.Println(item.Data.Title)
}

// Bibliography formats come back raw.
bib, err := c.CollectionItems("ABCD2345", nil).Format(ctx, "bibtex")
```

`Collect` gathers all items into a slice and `Total` returns the match count without downloading the items. Nil `*Params` is fine everywhere.

Other reads: `Item`, `Children`, `Collections`, `CollectionsSub`, `AllCollections` (a sorted tree), `Tags`, `Searches`, `Groups`, `KeyInfo`, `Deleted`, `FullText`, `ItemVersions`, `Settings`, `Setting`, `File`, `Dump`, and the schema calls `ItemTypes`, `ItemFields` and `ItemTemplate`.

### Conditional reads

Set `Params.IfModifiedSinceVersion` to the version you last saw. It is sent as the `If-Modified-Since-Version` header, and a `304 Not Modified` comes back as `gotero.ErrNotModified`. A 304 is not retried. `All`, `Collect` and `FormatAll` send the header on the first page only. For `Item` the value is the item's version; for lists it is the library version. `Settings` and `Setting` take `gotero.IfModifiedSince(version)` instead, because they have no `Params`. For one collection, call `CollectionIfModified(ctx, key, version)` with the collection's version.

```go
page, err := c.Items(&gotero.Params{IfModifiedSinceVersion: lastSeen}).Page(ctx)
if errors.Is(err, gotero.ErrNotModified) {
	return cached, nil // nothing changed since lastSeen
}
lastSeen = page.LastModifiedVersion
```

### Write

```go
tpl, err := c.ItemTemplate(ctx, "book", "")
tpl.Title = "Ocean Currents"
tpl.SetField("publisher", "MIT Press")
res, err := c.CreateItems(ctx, []gotero.ItemData{tpl})
if err := res.Err(); err != nil { // per-object failures
	return err
}

// Read, change, write back. Fields gotero has no struct field for are kept.
item, err := c.Item(ctx, "ABCD2345", nil)
item.Data.Title = "Corrected title"
version, err := c.UpdateItem(ctx, item) // sends If-Unmodified-Since-Version
```

Fields without a struct field, such as `publisher` or Zotero's own `extra`, live in `ItemData.Fields`; read them with `Field(name)` and set them with `SetField(name, value)`. An item built by hand leaves empty fields out of the JSON, so call `Clear(name)` to send a field's empty value (`""`, `[]` or `{}`) and remove its content. Setting `Tags` or another list to nil on an item you read does the same. Copying an `ItemData` shares its maps and slices; `SetField` and `Clear` copy before they write, and `Clone` gives a fully independent copy to change in place.
Writes are split at 50 objects per request. `WriteResult` maps the `int` index of each object in your slice to its outcome (`res.Success[0]`, `res.Failed[3]`), whatever chunk it travelled in. `AddToCollection`, `RemoveFromCollection` and `AddTags` skip items that need no change, and those appear in no map. Creates carry a `Zotero-Write-Token`, so a retried request cannot create duplicates. A stale version returns an error that matches `gotero.ErrPreconditionFailed`. Pass `gotero.IfVersion(n)` to make a bulk write conditional on the library version.

`UpdateItem` patches only what you send. `ReplaceItem` and `ReplaceCollection` use `PUT` and replace the whole object: a field the data leaves out is removed on the server, and empty tags and relations are sent as empty so they are cleared, as are collections for a top-level item. Both send the object's version as `If-Unmodified-Since-Version`, or the one you give with `IfVersion`, which for these single-object writes names the object's version. They return the new version.

```go
item.Data.Tags = nil
version, err := c.ReplaceItem(ctx, item)
version, err = c.ReplaceCollection(ctx, col)

// Saved searches are updated by key and version, 50 per request.
res, err := c.UpdateSearches(ctx, searches)
```

Library settings such as `tagColors` are `Setting` values: raw JSON in `Value` and the `Version` it last changed at.

```go
settings, libVersion, err := c.Settings(ctx)
version, err := c.SetSettings(ctx, map[string]gotero.Setting{"tagColors": {Value: raw}}, gotero.IfVersion(libVersion))
version, err = c.DeleteSetting(ctx, "tagColors")
```

`c.Settings(ctx, gotero.Since(libVersion))` returns only the settings changed after that library version.

`SetSettings` and `DeleteSetting` need the library version. Without `IfVersion` they fetch the current one first. A `Setting` you read keeps its `Version` and sends it back; one built by hand sends none. Setting keys are letters, digits and underscores, and a `Value` of JSON `null` counts as missing; both are refused before a request is sent. Settings work in user and group libraries.

### Upload files

```go
res, err := c.UploadAttachments(ctx, []string{"paper.pdf", "notes.pdf"}, "PARENTKEY")
for _, f := range res.Failure {
	log.Println(f.Path, f.Err)
}
```

Each file is reported in `Success`, `Unchanged` (Zotero already had it) or `Failure`.

### Export a collection

```go
rep, err := c.ExportCollection(ctx, "Thesis", "./pdfs", gotero.ExportOptions{Concurrency: 8})
fmt.Println(rep.Downloaded, rep.Skipped, rep.Failed)
```

The tree below the top-level collection `Thesis` becomes folders. Only attachments with a stored PDF are downloaded, and every file ends in `.pdf`. Linked files have nothing on Zotero's servers and count as skipped.

Every file is written through `os.Root` on the output directory, so no name or symlink can put one outside it. Downloads are checked against the md5 Zotero reports; a mismatch or a failed transfer leaves nothing behind. Each folder gets a `.gotero.json` that records which attachment each file holds. Exporting again skips files that are unchanged and replaces a file whose attachment changed, instead of adding `a (2).pdf` beside it. A different attachment with the same name still gets a suffix.

Failures of single files are in the report. A collection or an item's children that could not be listed make `ExportCollection` return an error once the rest of the export has finished.

### Errors

```go
if errors.Is(err, gotero.ErrNotFound) { ... }

var apiErr *gotero.APIError
if errors.As(err, &apiErr) {
	log.Println(apiErr.StatusCode, apiErr.URL, apiErr.Body)
}
```

Sentinels: `ErrNotModified`, `ErrBadRequest`, `ErrUnauthorized`, `ErrForbidden`, `ErrNotFound`, `ErrConflict`, `ErrPreconditionFailed`, `ErrRequestTooLarge`, `ErrPreconditionRequired`, `ErrTooManyRequests`, `ErrServiceUnavailable`. Local mode without `WithLocalKey` returns `ErrReadOnly` from every write.

### Rate limits and keys

The client waits out `Backoff` headers before sending any further request, retries 429 and 503 responses after `Retry-After` up to `WithMaxRetries` times (default 3), and shares that state across goroutines. It sends the API key only to the API host, never to the storage host a file download redirects to.

## Command line

```sh
export ZOTERO_API_KEY=...
export ZOTERO_GROUP_ID=123456      # or ZOTERO_USER_ID

gotero collections
gotero items -q ocean -tag to-read -type book -limit 50
gotero items -all -format bibtex > library.bib
gotero tags
gotero export -output-dir ./pdfs -concurrency 8 "Thesis"
gotero upload -parent ABCD2345 paper.pdf notes.pdf

# Zotero desktop 10+: get a local key, then write through it
export ZOTERO_LOCAL_KEY=$(gotero authorize -app gotero)
gotero -local upload paper.pdf
```

Global flags, which go before the command or after it: `-user ID`, `-group ID`, `-api-key KEY`, `-local`, `-local-key KEY` and `-debug`. A flag overrides the matching environment variable. The key never appears in logs or help output. A key given with `-api-key` lands in your shell history, so prefer `ZOTERO_API_KEY`.

## Releasing

Push a tag named `v3.x.y` on `master`. The release workflow builds the CLI binaries, creates the GitHub release, and asks proxy.golang.org to index the version.

## License

MIT
