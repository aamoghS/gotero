// Package gotero is a Go client for the Zotero Web API v3.
//
// The client is implemented in package [zotero]. This package re-exports every
// exported name of it, so code can import either path and mix the two: a
// gotero.Client is a [zotero.Client], and the error values are the same. The
// methods and struct fields of the types are documented in package [zotero].
//
// Create a Client for a user or group library, then read through lazy List
// values and write through the Create, Update and Delete methods:
//
//	c, err := gotero.New(gotero.Library{Type: gotero.GroupLibrary, ID: "123"}, key)
//	for item, err := range c.Items(&gotero.Params{Q: "ocean"}).All(ctx) {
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
package gotero

import (
	"log/slog"
	"net/http"

	"github.com/aamoghS/gotero/v3/zotero"
)

// LibraryType selects between a personal and a group library.
type LibraryType = zotero.LibraryType

// Library identifies one Zotero library. ID is the numeric user or group ID.
type Library = zotero.Library

// Client talks to one Zotero library. It is safe for concurrent use.
type Client = zotero.Client

// Option customises a Client.
type Option = zotero.Option

// APIError is returned for any non-2xx response. Body holds at most the first
// 4 KiB of the response.
type APIError = zotero.APIError

// Params are the query parameters shared by Zotero's list endpoints. Zero
// values are omitted. Methods accept a nil *Params.
type Params = zotero.Params

// List is a lazy query against one list endpoint. Nothing is requested until
// Page, All, Collect, Total or Format is called.
type List[T any] = zotero.List[T]

// Page is one page of a List.
type Page[T any] = zotero.Page[T]

// Item is a Zotero item as returned by the API.
type Item = zotero.Item

// ItemData holds an item's fields. Fields without a typed counterpart live in
// Fields, keyed by their JSON name, so that reading an item and writing it
// back loses nothing. Zotero's own "Extra" field is Fields["extra"].
//
// A typed field that is empty is left out of the JSON unless the server sent
// it, so clearing a field you read works and new items stay small. Clear
// empties a field of an item you built yourself.
//
// Copying an ItemData shares its maps and slices with the original. SetField
// and Clear leave the original alone; call Clone before changing anything else
// in place.
type ItemData = zotero.ItemData

// Collection is a Zotero collection as returned by the API.
type Collection = zotero.Collection

// CollectionData holds a collection's fields; unknown fields live in Extra.
type CollectionData = zotero.CollectionData

// CollectionNode is a collection with its subcollections.
type CollectionNode = zotero.CollectionNode

// Creator is an author or contributor. Single-field names use Name.
type Creator = zotero.Creator

// Tag is a tag on an item. Type 1 marks an automatic tag.
type Tag = zotero.Tag

// LibraryInfo describes the library an object belongs to.
type LibraryInfo = zotero.LibraryInfo

// Links are the hypermedia links of an object.
type Links = zotero.Links

// Link is one hypermedia link.
type Link = zotero.Link

// ItemMeta is server-computed item metadata.
type ItemMeta = zotero.ItemMeta

// CollectionMeta is server-computed collection metadata.
type CollectionMeta = zotero.CollectionMeta

// Relation is the value of one relations entry. Zotero sends a string for a
// single target and an array for several; both decode to a slice.
type Relation = zotero.Relation

// ParentRef is the key of a parent object. The empty value means no parent
// and is written as false, which is how Zotero spells a top-level collection.
type ParentRef = zotero.ParentRef

// Flag is a boolean that Zotero sends as 0 or 1.
type Flag = zotero.Flag

// DeletedObjects lists the keys deleted since a library version.
type DeletedObjects = zotero.DeletedObjects

// Search is a saved search.
type Search = zotero.Search

// SearchData holds a saved search's name and conditions.
type SearchData = zotero.SearchData

// SearchCondition is one clause of a saved search.
type SearchCondition = zotero.SearchCondition

// TagEntry is a tag as listed by the tag endpoints.
type TagEntry = zotero.TagEntry

// TagMeta says how often a tag is used and whether it is automatic (Type 1).
type TagMeta = zotero.TagMeta

// Setting is one library setting, such as tagColors or lastPageIndex_u_ABCD2345.
// Value is the setting's JSON as Zotero stores it. Version is the library
// version at which the setting last changed; it is left out of a write when 0.
type Setting = zotero.Setting

// ReadOption customises a single-object read, such as Setting.
type ReadOption = zotero.ReadOption

// FullTextContent is the indexed full text of an attachment. PDFs report
// pages, other files report characters.
type FullTextContent = zotero.FullTextContent

// Group is a group the user belongs to.
type Group = zotero.Group

// GroupData describes a group.
type GroupData = zotero.GroupData

// KeyInfo describes an API key and what it may access.
type KeyInfo = zotero.KeyInfo

// KeyAccess is the permission set of an API key.
type KeyAccess = zotero.KeyAccess

// KeyPermissions are the rights a key has on one library.
type KeyPermissions = zotero.KeyPermissions

// ItemTypeInfo names an item type.
type ItemTypeInfo = zotero.ItemTypeInfo

// FieldInfo names an item or creator field.
type FieldInfo = zotero.FieldInfo

// CreatorTypeInfo names a creator type.
type CreatorTypeInfo = zotero.CreatorTypeInfo

// WriteFailure describes one object a multi-object write rejected.
type WriteFailure = zotero.WriteFailure

// WriteResult merges the responses of every chunk of a multi-object write.
// Map keys are indexes into the slice passed to the call.
type WriteResult = zotero.WriteResult

// WriteOption customises a write call.
type WriteOption = zotero.WriteOption

// ExportOptions tunes ExportCollection.
type ExportOptions = zotero.ExportOptions

// ExportError is one item the export could not finish.
type ExportError = zotero.ExportError

// ExportReport counts what an export did. Skipped covers PDFs without a stored
// file (linked files and URLs) and files already present with the same
// checksum. Errors holds one entry per failure.
type ExportReport = zotero.ExportReport

// UploadedFile is one file that now has a stored attachment item.
type UploadedFile = zotero.UploadedFile

// UploadFailure is a file that could not be uploaded. Key is the attachment
// item created for it, empty when the failure came before item creation. A
// non-empty Key means an attachment item without a file is left in the library.
type UploadFailure = zotero.UploadFailure

// UploadResult reports every file individually. Unchanged files were already
// in Zotero's storage (same checksum), so nothing was transferred.
type UploadResult = zotero.UploadResult

// LocalKey is a key issued by the Zotero desktop local API.
type LocalKey = zotero.LocalKey

// PublicationOptions says where SyncPublications looks for the user's papers.
type PublicationOptions = zotero.PublicationOptions

// Publication is one paper of a PublicationReport.
type Publication = zotero.Publication

// PublicationReport says what SyncPublications did, or with DryRun would do.
type PublicationReport = zotero.PublicationReport

const (
	// UserLibrary is a personal library, addressed by the numeric user ID.
	UserLibrary LibraryType = zotero.UserLibrary
	// GroupLibrary is a group library, addressed by the numeric group ID.
	GroupLibrary LibraryType = zotero.GroupLibrary
)

// Sentinel errors for Zotero API failure statuses. Match them with errors.Is.
// ErrNotModified is the answer to a conditional read, see
// Params.IfModifiedSinceVersion, rather than a failure.
var (
	ErrNotModified          = zotero.ErrNotModified
	ErrBadRequest           = zotero.ErrBadRequest
	ErrUnauthorized         = zotero.ErrUnauthorized
	ErrForbidden            = zotero.ErrForbidden
	ErrNotFound             = zotero.ErrNotFound
	ErrConflict             = zotero.ErrConflict
	ErrPreconditionFailed   = zotero.ErrPreconditionFailed
	ErrRequestTooLarge      = zotero.ErrRequestTooLarge
	ErrPreconditionRequired = zotero.ErrPreconditionRequired
	ErrTooManyRequests      = zotero.ErrTooManyRequests
	ErrServiceUnavailable   = zotero.ErrServiceUnavailable
)

// Errors raised by the client before any request is sent.
var (
	ErrReadOnly     = zotero.ErrReadOnly
	ErrNotUserLib   = zotero.ErrNotUserLib
	ErrNoStoredFile = zotero.ErrNoStoredFile
)

// WithHTTPClient makes the Client use hc. Its Transport is wrapped, so the
// API key is only ever attached to requests for the API host.
func WithHTTPClient(hc *http.Client) Option {
	return zotero.WithHTTPClient(hc)
}

// WithBaseURL overrides the API root, for proxies and tests.
func WithBaseURL(u string) Option {
	return zotero.WithBaseURL(u)
}

// WithLocal targets the Zotero desktop local API. It always uses user ID 0
// for the user library and never sends the apiKey given to New, so a
// zotero.org key cannot reach whatever listens on the local port. Without
// WithLocalKey the library is read-only and writes fail with ErrReadOnly.
func WithLocal() Option {
	return zotero.WithLocal()
}

// WithLocalKey targets the Zotero desktop local API, like WithLocal, and
// enables writes, which Zotero 10 and later accept. key is a local API key
// from AuthorizeLocal; zotero.org keys do not work locally. It is sent on
// writes only, as reads need none. The client cannot tell Zotero from another
// program listening on 127.0.0.1:23119 while Zotero is closed, so the key
// reaches whatever holds that port.
func WithLocalKey(key string) Option {
	return zotero.WithLocalKey(key)
}

// WithMaxRetries bounds how often a 429 or 503 response is retried.
func WithMaxRetries(n int) Option {
	return zotero.WithMaxRetries(n)
}

// WithConcurrency sets how many page requests List.All keeps in flight and how
// many files UploadAttachments sends at once. The default is 4; 1 disables
// parallelism.
func WithConcurrency(n int) Option {
	return zotero.WithConcurrency(n)
}

// WithUserAgent sets the User-Agent header.
func WithUserAgent(ua string) Option {
	return zotero.WithUserAgent(ua)
}

// WithLogger sends client diagnostics to l. The default discards them.
func WithLogger(l *slog.Logger) Option {
	return zotero.WithLogger(l)
}

// New builds a Client for lib. apiKey may be empty for public libraries and
// for local mode.
func New(lib Library, apiKey string, opts ...Option) (*Client, error) {
	return zotero.New(lib, apiKey, opts...)
}

// IfModifiedSince makes a read conditional on the data having changed after
// version v (If-Modified-Since-Version), and fails it with ErrNotModified
// otherwise. For Settings v is a library version, for Setting the setting's
// version. It is the option form of Params.IfModifiedSinceVersion.
func IfModifiedSince(v int) ReadOption {
	return zotero.IfModifiedSince(v)
}

// Since limits Settings to the settings changed after library version v
// (the since query parameter). Setting refuses it.
func Since(v int) ReadOption {
	return zotero.Since(v)
}

// IfVersion makes a write conditional on the library still being at version
// v (If-Unmodified-Since-Version). Later chunks of the same call continue
// from the version each response reports. A changed library fails the call
// with ErrPreconditionFailed.
func IfVersion(v int) WriteOption {
	return zotero.IfVersion(v)
}
