# Command line tool

`gotero` lists and exports Zotero libraries, uploads files, signs you in, syncs My Publications, and gets local API keys.

## Install

1. Download the file for your system from the [latest release](https://github.com/aamoghS/gotero/releases/latest). There are builds for Linux, macOS, and Windows on amd64 and arm64.
2. Unpack it and open a terminal in that folder.
3. Run `./gotero login`, or `.\gotero login` in PowerShell, and approve access in your browser.

To type `gotero` from any folder, move the program to a folder on your `PATH`.

With Go 1.27 or later you can build it instead. [`login`](#login) in this build asks you to paste an API key.

```sh
go install github.com/aamoghS/gotero/v3/cmd/gotero@latest
```

## Usage

```text
gotero [global flags] <command> [command flags] [args]
```

Put flags before positional arguments. Flag parsing stops at the first argument that is not a flag.

The easy way to start is [`gotero login`](#login). Or set the key and library yourself.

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

A flag overrides the matching environment variable, and both override the [saved sign-in](#saved-sign-in). These rules choose the library.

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

## Saved sign-in

[`gotero login`](#login) saves your key and user ID, and [`publications sync`](publications.md) saves where it looks for your papers, with the library they are for. They are in this file.

| System | File |
| --- | --- |
| Windows | `%AppData%\gotero\config.json` |
| macOS | `~/Library/Application Support/gotero/config.json` |
| Linux | `~/.config/gotero/config.json`, or under `$XDG_CONFIG_HOME` |

The keys are stored as plain text, so anyone who can read the file can use them. On Linux and macOS only your account can read it. On Windows it has the permissions of your AppData folder. Run `gotero logout` on a shared computer.

Each setting comes from the first of these that has it: the flag, the environment variable, the file.

- The saved user ID is used only when no user or group is given.
- The saved zotero.org key is never sent with `-local`.
- The saved local key is used only with `-local`. It does not turn local mode on.
- A damaged file stops commands with an error. `gotero logout` deletes it.

## Commands

### login

```text
gotero login [-local]
```

Signs you in once. The tool saves the key, prints your username, and never prints the key.

Release binaries open zotero.org in your browser, where you sign in and approve gotero. The answer comes back to a port on `127.0.0.1`. The tool waits 5 minutes, and Ctrl+C cancels.

A build with no registered OAuth client, such as one from `go install`, opens the page that creates a key, with the settings filled in. Create the key and paste it into the terminal. The input is hidden where the terminal allows it. The default Git Bash window does not, and the tool says so.

With `-local`, the tool asks Zotero desktop 10 or later for a local key. Choose **Always Allow**. A single-use key is not saved.

In a terminal, `login` then offers to [find your papers](publications.md#find-your-orcid-id). It asks before it sends your name to ORCID, and Enter means no.

Environment variables still override what was saved, and the command says so. Signing in as another user forgets the saved publication sources.

Signing in again revokes the zotero.org key it replaces, if gotero made that key in the browser. A replaced key that you pasted keeps working, and the command says so. If a key made in the browser cannot be checked or saved, it is revoked, or the command says where to delete it. A pasted key is left alone. A key from `-api-key` or `ZOTERO_API_KEY` is never revoked.

To build with your own OAuth client, [register an app](https://www.zotero.org/oauth/apps) and set `ZOTERO_OAUTH_CLIENT_KEY` and `ZOTERO_OAUTH_CLIENT_SECRET`, or set `main.oauthClientKey` and `main.oauthClientSecret` with `-ldflags -X`. A secret inside a released binary is not confidential.

### logout

```text
gotero logout
```

Deletes the saved keys and publication sources, and revokes the zotero.org key. If you pasted a key that another program also uses, that program loses access too.

If the key cannot be revoked, the command says so and exits with status 1. Delete the key on the [API keys page](https://www.zotero.org/settings/keys). A local key is only deleted from the file. Remove gotero in Zotero's settings to revoke it.

### publications

```text
gotero publications
gotero publications sync [-orcid ID] [-url URL] [-author NAME] [-name NAME] [-dry-run] [-every DURATION]
```

Without `sync`, prints each item of My Publications as title, year and DOI, separated by tabs.

`sync` finds your papers and adds them to My Publications, **which is public on your zotero.org profile**. See [My Publications](publications.md).

| Flag | Meaning |
| --- | --- |
| `-orcid ID` | Your ORCID iD |
| `-url URL` | A web page that lists your papers. Repeat the flag for more pages. |
| `-author NAME` | Your family name. Required with `-url`. |
| `-name NAME` | Your name as `"Given Family"`, to search ORCID for your iD |
| `-dry-run` | Print what would change and write nothing |
| `-every DURATION` | Keep running and sync at this interval, `1h` or longer |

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

`gotero login -local` saves a local key, and `-local` commands then use it. Or keep the key yourself.

```sh
export ZOTERO_LOCAL_KEY=$(gotero authorize -app gotero)
gotero -local upload paper.pdf
```

If `ZOTERO_GROUP_ID` or `ZOTERO_USER_ID` is set, these commands use that library through Zotero desktop.

## Output and exit status

The `collections`, `tags`, `upload`, `authorize`, `login`, and `publications` commands and the error messages replace control characters and bidirectional controls with escapes such as `\x1b` or `\u202e`, so a name cannot control your terminal or reorder what you read. BibTeX and RIS output is printed as the server sent it.

| Exit status | Meaning |
| --- | --- |
| 0 | Success, or help was requested |
| 1 | The command failed |
| 2 | Wrong usage, such as an unknown command or flag |
