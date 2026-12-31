# Command line tool

`gotero` lists and exports Zotero libraries, uploads files, and gets local API keys.

## Install

Install with Go 1.27 or later.

```sh
go install github.com/aamoghS/gotero/v3/cmd/gotero@latest
```

You can also download a binary from the [releases page](https://github.com/aamoghS/gotero/releases). Releases have builds for Linux, macOS, and Windows on amd64 and arm64.

## Usage

```text
gotero [global flags] <command> [command flags] [args]
```

Put flags before positional arguments. Flag parsing stops at the first argument that is not a flag.

```sh
export ZOTERO_API_KEY=...
export ZOTERO_GROUP_ID=123456      # or ZOTERO_USER_ID

gotero collections
gotero items -q ocean -tag to-read -type book -limit 50
gotero items -all -format bibtex > library.bib
gotero tags
gotero export -output-dir ./pdfs -concurrency 8 "Thesis"
gotero upload -parent ABCD2345 paper.pdf notes.pdf
```

In PowerShell, set a variable with `$env:ZOTERO_API_KEY = "..."`.

## Global flags

Global flags can go before the command or after it.

| Flag | Environment variable | Meaning |
| --- | --- | --- |
| `-user ID` | `ZOTERO_USER_ID` | User library ID |
| `-group ID` | `ZOTERO_GROUP_ID` | Group library ID |
| `-api-key KEY` | `ZOTERO_API_KEY` | API key |
| `-local` | None | Use the Zotero desktop local API. It is read-only without a local key. |
| `-local-key KEY` | `ZOTERO_LOCAL_KEY` | Local API key from `authorize` |
| `-debug` | None | Log requests |

A flag overrides the matching environment variable. These rules choose the library.

- `-user` or `-group` overrides both ID variables.
- You cannot use `-user` and `-group` together.
- If both ID variables are set, choose one with `-user` or `-group`.
- With `-local` and no ID, the tool uses your user library.
- With `-local`, the user library ID is ignored, because the local API always uses `0`.

Typing `-local-key` turns local mode on. The variable `ZOTERO_LOCAL_KEY` does not, so add `-local` when you use it.

The key never appears in logs or help output. A key that you give with `-api-key` or `-local-key` lands in your shell history and in the process list, so prefer the environment variables. A key typed into an `export` line lands in the history too. In Bash, this reads the key without storing it there:

```bash
read -rs ZOTERO_API_KEY && export ZOTERO_API_KEY
```

## Commands

### collections

```text
gotero collections
```

Prints the collection tree. Each line has the name, the key, and the number of items. Subcollections are indented, and siblings are sorted by name.

### items

```text
gotero items [-q TEXT] [-tag TAG] [-type TYPE] [-limit N] [-all] [-format json|bibtex|ris]
```

Lists items, children included.

| Flag | Meaning |
| --- | --- |
| `-q TEXT` | Search text |
| `-tag TAG` | Only items with this tag. Repeat the flag to require several tags. |
| `-type TYPE` | Only this item type, such as `book` |
| `-limit N` | Items per page |
| `-all` | Fetch every page |
| `-format FORMAT` | `json`, `bibtex`, or `ris`. The default is `json`. |

Without `-all`, the command prints one page. With `-all`, it asks for 100 items per page unless you set `-limit`. JSON output is an indented array.

### tags

```text
gotero tags
```

Prints one tag per line, followed by a tab and the number of items.

### export

```text
gotero export [-output-dir DIR] [-concurrency N] <collection>
```

Downloads the PDFs of a top-level collection and its subcollections. See [export a collection](files.md#export-a-collection).

| Flag | Meaning |
| --- | --- |
| `-output-dir DIR` | Folder for the PDFs. The default is the current folder. |
| `-concurrency N` | Items processed at once. The default is 8. |

The command prints the number of downloaded, skipped, and failed files. Errors and progress logs go to standard error. It fails if any download fails.

### upload

```text
gotero upload [-parent KEY] [-concurrency N] <file>...
```

Uploads files as stored attachments. See [upload files](files.md#upload-files).

| Flag | Meaning |
| --- | --- |
| `-parent KEY` | Key of the item to attach the files to |
| `-concurrency N` | Files transferred at once. The default is 4. |

The command prints one line for each file, marked `uploaded`, `unchanged`, or `failed`, with the path and the key or error. Failed lines go to standard error. It fails if any file fails.

### authorize

```text
gotero authorize [-app NAME]
```

Asks Zotero desktop 10 or later for a local API key that allows writes. Zotero shows a permission dialog.

| Flag | Meaning |
| --- | --- |
| `-app NAME` | App name that Zotero shows in the dialog. The default is `gotero`. |

The command prints the key on standard output and its messages on standard error. It uses local mode by itself. If you choose **Allow** instead of **Always Allow**, the key is single-use, and the command says so.

## Local writes

Turn on local access in Zotero first. See [Zotero desktop local API](local-api.md#write).

```sh
export ZOTERO_LOCAL_KEY=$(gotero authorize -app gotero)
gotero -local upload paper.pdf
```

If `ZOTERO_GROUP_ID` or `ZOTERO_USER_ID` is set, these commands use that library through Zotero desktop.

## Output and exit status

The `collections`, `tags`, `upload`, and `authorize` commands and the error messages replace control characters with escapes such as `\x1b`, so a name cannot control your terminal. BibTeX and RIS output is printed as the server sent it.

| Exit status | Meaning |
| --- | --- |
| 0 | Success, or help was requested |
| 1 | The command failed |
| 2 | Wrong usage, such as an unknown command or flag |

[Documentation index](index.md)
