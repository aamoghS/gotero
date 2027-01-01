# Files

The examples use a `Client` named `c` and a `context.Context` named `ctx`.

## Stream a stored file

`File` returns the stored file of an attachment item as a stream. Close the reader when you are done.

```go
rc, err := c.File(ctx, "ABCD2345")
if err != nil {
	return err
}
defer rc.Close()
if _, err := io.Copy(os.Stdout, rc); err != nil {
	return err
}
```

In [local mode](local-api.md), Zotero desktop answers with the location of the file instead of its bytes. `File` then opens that file on disk.

## Save a file to a folder

`Dump` saves the stored file of an attachment into a folder and returns the path.

```go
path, err := c.Dump(ctx, "ABCD2345", "./pdfs")
if err != nil {
	return err
}
fmt.Println(path)
```

- The name comes from the file name or title of the item, made safe for the file system. A PDF always ends in `.pdf`.
- `Dump` never overwrites a different file that is already there. It picks a name with a suffix such as ` (2)`.
- If a file with the same checksum is already there, `Dump` downloads nothing and returns that path.
- A second `Dump` of the same attachment replaces its own earlier file. The `.gotero.json` file in the folder records which file belongs to which attachment. Changes you made to that file, such as PDF annotations, are lost.
- Only attachments with a stored file work. Others fail with `gotero.ErrNoStoredFile`.

The client compares checksums for PDFs and `imported_file` attachments. Zotero zips web page snapshots, so their checksum does not describe the downloaded file.

## Upload files

`UploadAttachments` uploads local files as stored attachments. Pass the key of a parent item, or an empty string for attachments with no parent.

```go
res, err := c.UploadAttachments(ctx, []string{"paper.pdf", "notes.pdf"}, "PARENTKEY")
if err != nil {
	return err
}
for _, f := range res.Failure {
	log.Println(f.Path, f.Err)
}
```

The client creates one `imported_file` attachment item for each file. It then asks Zotero to authorize the upload, sends the file to Zotero storage, and registers it. It sends up to 4 files at once, or the number you set with `WithConcurrency`.

Each file appears in one list of the `UploadResult`.

| List | Meaning |
| --- | --- |
| `Success` | The file was uploaded. |
| `Unchanged` | Zotero already had the file, so nothing was transferred. |
| `Failure` | The upload failed. `Err` says why. |

Each call creates new attachment items, including for files that it reports as `Unchanged`. A failure with a non-empty `Key` leaves an attachment item without a file in the library. The call returns an error only when it could not attempt anything, such as in read-only local mode.

The client refuses to send a file when the storage URL that Zotero returns is not `https`, unless the client itself uses plain `http`. The same rule applies to every redirect from the storage host. The client follows an allowed redirect and refuses the others before it sends anything to them.

## Export a collection

`ExportCollection` downloads every stored PDF in a top-level collection and its subcollections.

```go
rep, err := c.ExportCollection(ctx, "Thesis", "./pdfs", gotero.ExportOptions{Concurrency: 8})
fmt.Println(rep.Downloaded, rep.Skipped, rep.Failed)
for _, e := range rep.Errors {
	log.Println(e)
}
if err != nil {
	return err
}
```

The name must match a top-level collection exactly. An unknown name fails with `gotero.ErrNotFound`. In this example, the collection `Thesis` becomes the folder `./pdfs/Thesis`, and each subcollection becomes a folder below it.

`ExportOptions.Concurrency` is the number of items processed at once. The default is 8.

### What the export downloads

Only attachments with a stored PDF are downloaded, and every file ends in `.pdf`. Linked files have nothing on the Zotero servers, so they count as skipped. Files that are already present with the same checksum also count as skipped.

### Safe writes

The client writes every file through `os.Root` on the output folder, so no name or symlink can put a file outside it. It checks each download against the MD5 checksum that Zotero reports. A mismatch or a failed transfer leaves nothing behind.

### Export again

Each folder with downloaded files gets a `.gotero.json` file that records which attachment each file holds. When you export again, the client skips unchanged files. It replaces the file of an attachment that changed, instead of adding `a (2).pdf` next to it. A different attachment with the same file name still gets a suffix, unless the file on disk already has the same content.

An export also replaces a file that you edited on disk. To keep annotations or other changes, copy the file out of the export folder first.

### Failures

`ExportReport` has the counts `Downloaded`, `Skipped`, and `Failed`, the list of downloaded paths in `Files`, and one entry in `Errors` for each failed file. A failed file does not stop the export. If the client cannot list a collection or the children of an item, it exports the rest and then returns an error.

[Documentation index](index.md)
