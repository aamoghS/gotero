// Package zotero is a Go client for the Zotero Web API v3.
//
// Create a Client for a user or group library, then read through lazy List
// values and write through the Create, Update and Delete methods:
//
//	c, err := zotero.New(zotero.Library{Type: zotero.GroupLibrary, ID: "123"}, key)
//	for item, err := range c.Items(&zotero.Params{Q: "ocean"}).All(ctx) {
//		...
//	}
//
// Every list endpoint returns a List[T]. Page fetches one page, All yields
// every item as an iter.Seq2 (fetching pages in parallel once the first page
// reports a total), Collect gathers everything, and Format returns Zotero's
// raw export formats such as bibtex.
//
// The client honors the Backoff, Retry-After and 429/503 rate-limit signals
// for all goroutines sharing it, attaches the API key only to requests for
// the API host, and maps failure statuses to errors that match sentinels such
// as ErrNotFound with errors.Is.
//
// WithLocal reads from the Zotero desktop local API. WithLocalKey, with a key
// from AuthorizeLocal, also writes through it on Zotero 10 and later.
//
// ExportCollection mirrors a collection tree to disk as PDFs, and
// UploadAttachments uploads local files as stored attachments. Both run their
// per-file work concurrently.
//
// # Links
//
//   - Documentation, https://aamoghs.github.io/gotero/
//   - Command line tool, https://aamoghs.github.io/gotero/cli.html
//   - Zotero plugin, https://aamoghs.github.io/gotero/plugin.html
package zotero
