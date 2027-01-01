# Writing to a library

Writes need an API key with write access to the library. To write through Zotero desktop instead, see [Zotero desktop local API](local-api.md). The examples use a `Client` named `c` and a `context.Context` named `ctx`.

## Create

Get an empty item from `ItemTemplate`, fill it in, and pass a slice to `CreateItems`.

```go
tpl, err := c.ItemTemplate(ctx, "book", "")
if err != nil {
	return err
}
tpl.Title = "Ocean Currents"
author := gotero.Creator{CreatorType: "author", FirstName: "Ada", LastName: "Lovelace"}
tpl.Creators = []gotero.Creator{author}
if err := tpl.SetField("publisher", "MIT Press"); err != nil {
	return err
}

res, err := c.CreateItems(ctx, []gotero.ItemData{tpl})
if err != nil {
	return err
}
if err := res.Err(); err != nil { // per-object failures
	return err
}
fmt.Println("created", res.Success[0])
```

`CreateItems`, `CreateCollections`, and `CreateSearches` send a random `Zotero-Write-Token` with each request, so a retried request cannot create duplicates.

For a creator with one name, set `Creator.Name` and leave `FirstName` and `LastName` empty.

## Item fields

Fields that have no struct field, such as `publisher` or the Zotero `extra` field, are in `ItemData.Fields`.

| Method | Effect |
| --- | --- |
| `Field(name)` | Returns the string value of a field that has no struct field |
| `SetField(name, value)` | Sets such a field. It returns an error for a name that has a struct field. |
| `Clear(name)` | Makes the next write send the empty value of the field |
| `Clone()` | Returns a copy that shares no maps or slices with the original |

An item that you build yourself leaves empty fields out of the JSON. To remove the content of a field on such an item, call `Clear(name)`. It sends `""`, `[]`, or `{}`. On an item that you read from the server, you can set `Tags` or another list to `nil` for the same effect.

A copy of an `ItemData` shares its maps and slices. `SetField` and `Clear` copy before they write. Call `Clone` before you change anything else in place.

Reading an item and writing it back keeps the fields that gotero has no struct field for. Collections keep theirs in `CollectionData.Extra`.

## Write results

Writes of many objects are split into requests of 50 objects. The `WriteResult` maps the index of each object in your slice to its outcome, in whichever request the object was sent.

| Field | Contents |
| --- | --- |
| `Success` | Keys of the objects that were written |
| `Successful` | The JSON that the server returned for those objects |
| `Unchanged` | Keys of the objects that needed no change on the server |
| `Failed` | A `WriteFailure` with `Key`, `Code`, and `Message` for each rejected object |
| `LastModifiedVersion` | The library version after the last request |

`res.Err()` returns `nil` when no object failed. Otherwise it returns one error that lists every failure. That error does not match the sentinel errors, so check `Failed[i].Code` to find out why an object was rejected.

When a request fails, the call returns an error together with the results of the earlier requests. In this example, `drafts` is a `[]gotero.ItemData`.

```go
res, err := c.CreateItems(ctx, drafts)
for i, key := range res.Success {
	fmt.Println(drafts[i].Title, key)
}
for i, f := range res.Failed {
	fmt.Println(drafts[i].Title, f.Code, f.Message)
}
if err != nil {
	return err
}
```

## Update

`UpdateItem` patches one item. It changes only what you send. It sends the version of the item as `If-Unmodified-Since-Version` and returns the new version.

```go
item, err := c.Item(ctx, "ABCD2345", nil)
if err != nil {
	return err
}
item.Data.Title = "Corrected title"
version, err := c.UpdateItem(ctx, item)
if err != nil {
	return err
}
fmt.Println("new version", version)
```

| Method | Updates |
| --- | --- |
| `UpdateItem(ctx, item)` | One item |
| `UpdateItems(ctx, items)` | Many items |
| `UpdateCollection(ctx, col)` | One collection |
| `UpdateSearches(ctx, searches)` | Many saved searches |

## Replace

`ReplaceItem` and `ReplaceCollection` use `PUT` and replace the whole object. The server removes a field that the data leaves out. Empty tags and relations are sent as empty, so the server clears them. The same applies to the collections of a top-level item. A top-level collection is sent with no parent.

```go
item.Data.Tags = nil
version, err := c.ReplaceItem(ctx, item)
if err != nil {
	return err
}

col, err := c.Collection(ctx, "EFGH6789")
if err != nil {
	return err
}
col.Data.Name = "Thesis"
version, err = c.ReplaceCollection(ctx, col)
if err != nil {
	return err
}
fmt.Println("new version", version)
```

Both methods send the version of the object, or the version that you give with `IfVersion`. For these two methods, `IfVersion` means the object version, not the library version. They refuse an object with no key, an item with no `ItemType`, and a collection with no `Name`.

## Delete

| Method | Deletes |
| --- | --- |
| `DeleteItems(ctx, keys)` | Items |
| `DeleteCollections(ctx, keys)` | Collections |
| `DeleteSearches(ctx, keys)` | Saved searches |
| `DeleteTags(ctx, tags)` | Tags, from every item in the library |

Each method deletes 50 entries per request and returns the library version afterwards. Zotero requires a library version for a delete. Without `IfVersion`, the client fetches the current version first.

`DeleteTags` refuses the whole call if a tag name contains ` || ` or ends in ` ||`, because the server could split that name into other tags. Zotero desktop splits at every `||`, so in local mode `DeleteTags` refuses any name that contains `||`.

```go
version, err := c.DeleteItems(ctx, []string{"ABCD2345", "EFGH6789"})
if err != nil {
	return err
}
version, err = c.DeleteTags(ctx, []string{"to-read"}, gotero.IfVersion(version))
if err != nil {
	return err
}
fmt.Println("library version", version)
```

## Versions

Version checks stop a write from overwriting a newer edit.

- A write of one object sends the version of that object.
- `UpdateItems` and `UpdateSearches` send the version of each object with the object.
- `IfVersion(n)` makes a write of many objects conditional on the library still being at version `n`. Later requests of the same call continue from the version that each response reports.

When the server refuses a request because a version is old, the error matches `gotero.ErrPreconditionFailed`. A write of one object without a version fails with `gotero.ErrPreconditionRequired` before a request is sent.

A write changes versions. Read an object again before you write it a second time.

## Tags

`AddTags` adds tags to items and keeps the tags they already have. The items must carry the tags and version that you read.

```go
items, err := c.Top(&gotero.Params{Q: "ocean"}).Collect(ctx)
if err != nil {
	return err
}
res, err := c.AddTags(ctx, items, []string{"sea", "to-read"})
if err != nil {
	return err
}
if err := res.Err(); err != nil {
	return err
}
```

`AddTags` does not send an item that already has all the tags, and that item appears in no map of the result. To remove a tag from every item, use `DeleteTags`. To list tags, use `Tags`. A `Tag` with `Type` 1 is an automatic tag.

## Collections

An empty `ParentCollection` means a top-level collection.

```go
col := gotero.CollectionData{Name: "Thesis"}
res, err := c.CreateCollections(ctx, []gotero.CollectionData{col})
if err != nil {
	return err
}
if err := res.Err(); err != nil {
	return err
}

items, err := c.Top(&gotero.Params{Tag: []string{"to-read"}}).Collect(ctx)
if err != nil {
	return err
}
res, err = c.AddToCollection(ctx, res.Success[0], items)
if err != nil {
	return err
}
```

`AddToCollection` and `RemoveFromCollection` skip items that need no change, and those items appear in no map of the result. The items must carry the collections and version that you read.

## Saved searches

A saved search has a name and a list of conditions.

```go
search := gotero.SearchData{
	Name: "Ocean books",
	Conditions: []gotero.SearchCondition{
		{Condition: "title", Operator: "contains", Value: "ocean"},
		{Condition: "itemType", Operator: "is", Value: "book"},
	},
}
res, err := c.CreateSearches(ctx, []gotero.SearchData{search})
if err != nil {
	return err
}
if err := res.Err(); err != nil {
	return err
}
```

`UpdateSearches` updates searches by key and version. It always sends the name and conditions, so pass each search as you read it. It refuses an entry with no key before it sends anything.

```go
searches, err := c.Searches(nil).Collect(ctx)
if err != nil {
	return err
}
for i := range searches {
	searches[i].Data.Name = "Old " + searches[i].Data.Name
}
res, err := c.UpdateSearches(ctx, searches)
if err != nil {
	return err
}
if err := res.Err(); err != nil {
	return err
}
```

## Settings

Library settings such as `tagColors` are `Setting` values. `Value` holds the raw JSON, and `Version` is the library version at which the setting last changed. Settings work in user and group libraries.

| Method | Effect |
| --- | --- |
| `Settings(ctx)` | Returns every setting and the library version |
| `Setting(ctx, key)` | Returns one setting. A missing setting is `ErrNotFound`. |
| `SetSettings(ctx, settings)` | Creates or updates settings in one request |
| `DeleteSetting(ctx, key)` | Deletes one setting |

```go
settings, libVersion, err := c.Settings(ctx)
if err != nil {
	return err
}
fmt.Println(string(settings["tagColors"].Value))

raw := json.RawMessage(`[{"name":"to-read","color":"#2EA8E5"}]`)
version, err := c.SetSettings(ctx, map[string]gotero.Setting{"tagColors": {Value: raw}}, gotero.IfVersion(libVersion))
if err != nil {
	return err
}
version, err = c.DeleteSetting(ctx, "tagColors", gotero.IfVersion(version))
if err != nil {
	return err
}
```

`c.Settings(ctx, gotero.Since(libVersion))` returns only the settings that changed after that library version. `Setting` does not accept `Since`.

These rules apply to writes of settings.

- `SetSettings` and `DeleteSetting` need the library version. Without `IfVersion`, the client fetches the current version first.
- A `Setting` that you read keeps its `Version` and sends it back. A `Setting` that you build yourself sends none.
- A setting key can contain only letters, digits, and underscores.
- A `Value` that is empty or JSON `null` counts as missing.

The client refuses a bad key or a missing value before it sends a request.

## Full text

`FullTextContent` holds the indexed text of an attachment. PDFs report pages, and other files report characters.

```go
ft := gotero.FullTextContent{Content: "Ocean currents move heat.", IndexedPages: 1, TotalPages: 1}
if err := c.SetFullText(ctx, "ABCD2345", ft); err != nil {
	return err
}

stored, err := c.FullText(ctx, "ABCD2345")
if err != nil {
	return err
}
fmt.Println(stored.Content)
```

To find the items whose full text changed, use `NewFullText`. See [versions and sync](reading.md#versions-and-sync).

[Documentation index](index.md)
