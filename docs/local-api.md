# Zotero desktop local API

Zotero desktop serves a local API on `127.0.0.1:23119`. The client can read through it, and it can write through it with Zotero 10 or later.

## Read

Pass `gotero.WithLocal()` to `New`.

```go
local, err := gotero.New(gotero.Library{Type: gotero.UserLibrary}, "", gotero.WithLocal())
if err != nil {
	return err
}
for item, err := range local.Top(nil).All(ctx) {
	if err != nil {
		return err
	}
	fmt.Println(item.Data.Title)
}
```

The user library always has the ID `0` in local mode, so you can leave `ID` empty. A group library still needs its ID. A client with `WithLocal()` alone is read-only, and every write fails with `gotero.ErrReadOnly`. `File` and `Dump` open the file that Zotero desktop points to on disk.

Zotero desktop does not serve everything that zotero.org does. `ItemTemplate`, `ItemTags`, `CollectionTags` and `Deleted` fail with `gotero.ErrNotFound` in local mode, and `KeyInfo` does not work there. Build items by hand there, and read the tags of an item from `Item.Data.Tags`.

## Write

1. In Zotero, open **Settings**, then **Advanced**.
2. Turn on **Allow other applications on this computer to communicate with Zotero**.
3. Call `AuthorizeLocal` to ask Zotero for a key. Zotero shows a dialog with the buttons **Allow**, **Always Allow**, and **Deny**.
4. Create a client with `WithLocalKey`.

```go
local, err := gotero.New(gotero.Library{Type: gotero.UserLibrary}, "", gotero.WithLocal())
if err != nil {
	return err
}
k, err := local.AuthorizeLocal(ctx, "my app")
if err != nil {
	return err
}

c, err := gotero.New(gotero.Library{Type: gotero.UserLibrary}, "", gotero.WithLocalKey(k.Key))
if err != nil {
	return err
}
res, err := c.CreateItems(ctx, drafts)
if err != nil {
	return err
}
if err := res.Err(); err != nil {
	return err
}
```

Here `drafts` is a `[]gotero.ItemData`. The methods are the same as for [writes to zotero.org](writing.md).

`AuthorizeLocal` works on a local client only, and it needs an app name. It returns when the user answers the dialog.

| Answer | Result |
| --- | --- |
| Allow | A single-use key |
| Always Allow | A key that lasts, with `k.Remember` set to `true` |
| Deny | `gotero.ErrForbidden` |

Too many dialogs in one minute give `gotero.ErrTooManyRequests`, which the client does not retry. The default transport gives up after one minute without a response, so a user who takes longer fails the call.

On a Zotero version before 10, writes fail with `zotero: local API sent no Zotero-Server-ID; writes need Zotero 10 or later`.

## Key rules

- A key from **Allow** is single-use. The first successful write consumes it. Choose **Always Allow** for anything that writes more than once, such as `UploadAttachments`.
- The client sends the local key on writes only, because reads need none.
- In local mode, the client never sends the `apiKey` that you gave to `New`. A zotero.org key therefore does not reach whatever listens on the local port.
- zotero.org keys do not work with the local API.
- Do not pass a zotero.org key to `KeyInfo` on a local client. `KeyInfo(ctx, key)` puts that key in the request path.
- The client cannot tell Zotero from another program that listens on `127.0.0.1:23119` while Zotero is closed. The local key reaches whatever holds that port.
- A rejected key gives `gotero.ErrUnauthorized`. Ask for a new key with `AuthorizeLocal`.

The client reads the `Zotero-Server-ID` of the app once and sends it with every write. It reads the ID again after a write fails with status 412.

Local object versions are the versions of your Zotero app. They are not related to zotero.org versions.

## Command line

The command line tool gets a key with `gotero authorize`. See [local writes](cli.md#local-writes).

[Documentation index](index.md)
