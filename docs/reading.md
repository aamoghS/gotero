# Reading a library

The examples on this page use a `Client` named `c` and a `context.Context` named `ctx`. [Getting started](getting-started.md) shows how to create them.

## Lists

Every list endpoint returns a lazy `List[T]`. The client sends no request until you call a method on the list.

| Method | Result |
| --- | --- |
| `Page(ctx)` | One page. It honors `Limit` and `Start`. |
| `All(ctx)` | An iterator over every item, in order. It follows the pages for you and stops fetching when you break. |
| `Collect(ctx)` | Every item in a slice. |
| `Total(ctx)` | The number of matching items, without a download of the items. |
| `Format(ctx, format)` | The raw body of one page in an export format. |
| `FormatAll(ctx, format)` | An iterator over the raw body of every page in an export format. |

A `Page[T]` has `Items`, `TotalResults`, and `LastModifiedVersion`. `TotalResults` is -1 when the server sends no total.

```go
page, err := c.Items(&gotero.Params{Q: "ocean", Limit: 25}).Page(ctx)
if err != nil {
	return err
}
fmt.Println(page.TotalResults, len(page.Items))

for item, err := range c.Top(&gotero.Params{Tag: []string{"to-read"}}).All(ctx) {
	if err != nil {
		return err
	}
	fmt.Println(item.Data.Title)
}
```

`All` asks for 100 items per page unless you set `Limit`. It fetches the first page, then fetches the other pages in parallel, up to the concurrency of the client, when the server reports a total. Without a total, it follows the `rel="next"` links one page at a time. A failed request is the last element of the iteration.

Export formats such as `bibtex`, `ris`, `csljson`, and `bib` come back raw. You can concatenate the pages that `FormatAll` yields for line-oriented formats such as BibTeX and RIS.

```go
bib, err := c.CollectionItems("ABCD2345", nil).Format(ctx, "bibtex")
if err != nil {
	return err
}
os.Stdout.Write(bib)

for body, err := range c.Items(nil).FormatAll(ctx, "ris") {
	if err != nil {
		return err
	}
	os.Stdout.Write(body)
}
```

These methods return lists.

| Method | Contents | Element |
| --- | --- | --- |
| `Items(p)` | Every item, children included | `Item` |
| `Top(p)` | Top-level items | `Item` |
| `Trash(p)` | Items in the trash | `Item` |
| `Publications(p)` | Items in My Publications, for user libraries only | `Item` |
| `Children(key, p)` | Notes and attachments of an item | `Item` |
| `CollectionItems(key, p)` | Items in a collection, children included | `Item` |
| `CollectionItemsTop(key, p)` | Top-level items in a collection | `Item` |
| `Collections(p)` | Every collection | `Collection` |
| `CollectionsTop(p)` | Top-level collections | `Collection` |
| `CollectionsSub(key, p)` | Direct subcollections of a collection | `Collection` |
| `Tags(p)` | Every tag | `TagEntry` |
| `ItemTags(key, p)` | Tags on one item | `TagEntry` |
| `CollectionTags(key, p)` | Tags on the items in a collection | `TagEntry` |
| `Searches(p)` | Saved searches | `Search` |
| `Groups(p)` | Groups the user belongs to, for user libraries only | `Group` |

`Publications` and `Groups` fail with `ErrNotUserLib` on a group library.

## Parameters

Every list method takes a `*Params`. A `nil` value is fine everywhere. The client omits fields that hold their zero value.

| Field | Query parameter |
| --- | --- |
| `Limit`, `Start` | `limit`, `start` |
| `Sort`, `Direction` | `sort`, `direction` |
| `Q`, `QMode` | `q`, `qmode` |
| `ItemType` | `itemType` |
| `Tag` | One `tag` parameter for each entry |
| `Since` | `since` |
| `IncludeTrashed` | `includeTrashed=1` |
| `Include` | `include`, joined with commas |
| `Style`, `Locale` | `style`, `locale` |
| `Linkwrap` | `linkwrap=1` |
| `ItemKey`, `CollectionKey`, `SearchKey` | `itemKey`, `collectionKey`, `searchKey`, joined with commas |
| `IfModifiedSinceVersion` | None. It is sent as a header. See [conditional reads](#conditional-reads). |
| `Extra` | Any parameter that has no field |

## Single objects

| Method | Result |
| --- | --- |
| `Item(ctx, key, p)` | One item |
| `Collection(ctx, key)` | One collection |
| `AllCollections(ctx, root)` | The collection tree below `root`, with siblings sorted by name. An empty `root` means the whole library. |
| `NumItems(ctx)` | The number of top-level items |
| `NumCollectionItems(ctx, key)` | The number of items in a collection |
| `FullText(ctx, key)` | The indexed full text of an attachment. See [full text](writing.md#full-text). |
| `Settings(ctx)`, `Setting(ctx, key)` | Library settings. See [settings](writing.md#settings). |
| `KeyInfo(ctx, key)` | The permissions of an API key. An empty `key` means the key of the client. |
| `File(ctx, key)`, `Dump(ctx, key, dir)` | The stored file of an attachment. See [files](files.md). |

```go
item, err := c.Item(ctx, "ABCD2345", nil)
if err != nil {
	return err
}
fmt.Println(item.Data.Title, item.Data.Field("publisher"))

tree, err := c.AllCollections(ctx, "")
if err != nil {
	return err
}
for _, node := range tree {
	fmt.Println(node.Data.Name, len(node.Children))
}
```

`ItemData` has struct fields for common values such as `Title` and `Date`. Every other field, such as `publisher`, is in `ItemData.Fields`, and `Field(name)` reads it as a string. See [item fields](writing.md#item-fields).

## Conditional reads

A conditional read asks for data only if it changed after a version that you already have. Set `Params.IfModifiedSinceVersion` to the version you saw last. The client sends it as the `If-Modified-Since-Version` header. A `304 Not Modified` response comes back as `gotero.ErrNotModified`, and the client does not retry it.

```go
page, err := c.Items(&gotero.Params{IfModifiedSinceVersion: lastSeen}).Page(ctx)
switch {
case errors.Is(err, gotero.ErrNotModified):
	// Nothing changed since lastSeen. Keep your cached copy.
case err != nil:
	return err
default:
	lastSeen = page.LastModifiedVersion
}
```

For a list, the value is the library version. `All`, `Collect`, and `FormatAll` send the header on the first page only. For `Item`, the value is the version of the item.

Two kinds of read have their own form, because they take no `Params`.

- `Settings` and `Setting` take `gotero.IfModifiedSince(version)`. The value is the library version for `Settings` and the version of the setting for `Setting`.
- `CollectionIfModified(ctx, key, version)` reads one collection. The value is the version of the collection.

```go
col, err := c.CollectionIfModified(ctx, "ABCD2345", collectionVersion)
if errors.Is(err, gotero.ErrNotModified) {
	return nil
}
if err != nil {
	return err
}
fmt.Println(col.Data.Name)
```

## Versions and sync

The library has a version number that rises with changes. These calls tell you what changed.

| Call | Result |
| --- | --- |
| `LastModifiedVersion(ctx)` | The current version of the library |
| `ItemVersions(ctx, p)` | A map from item key to item version |
| `CollectionVersions(ctx, p)` | A map from collection key to collection version |
| `Deleted(ctx, since)` | Keys of collections, items, searches, tags, and settings deleted after `since` |
| `NewFullText(ctx, since)` | A map from item key to full text version, for content that changed after `since` |
| `Settings(ctx, gotero.Since(since))` | Settings changed after `since` |

Set `Params.Since` to limit a list, `ItemVersions`, or `CollectionVersions` to changes after a library version.

```go
current, err := c.LastModifiedVersion(ctx)
if err != nil {
	return err
}
changed, err := c.ItemVersions(ctx, &gotero.Params{Since: lastSeen})
if err != nil {
	return err
}
deleted, err := c.Deleted(ctx, lastSeen)
if err != nil {
	return err
}
fmt.Println(len(changed), "changed items,", len(deleted.Items), "deleted items")
lastSeen = current
```

## Schema

The schema calls describe item types and their fields.

| Call | Result |
| --- | --- |
| `ItemTypes(ctx)` | Every item type |
| `ItemFields(ctx)` | Every item field |
| `ItemTypeFields(ctx, itemType)` | The valid fields of an item type |
| `ItemCreatorTypes(ctx, itemType)` | The valid creator types of an item type |
| `CreatorFields(ctx)` | The fields a creator can have |
| `ItemTemplate(ctx, itemType, linkMode)` | An empty item of the given type |

`linkMode` applies to attachments only. It is `imported_file`, `imported_url`, `linked_file`, or `linked_url`. Pass an empty string for other item types.

```go
fields, err := c.ItemTypeFields(ctx, "book")
if err != nil {
	return err
}
for _, f := range fields {
	fmt.Println(f.Field, f.Localized)
}
```

[Documentation index](index.md)
