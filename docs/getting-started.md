# Getting started

In this page you write a program that prints the titles of items in your Zotero library.

## Install

You need Go 1.27 or later.

Create a module and add the library.

```sh
mkdir zotero-titles
cd zotero-titles
go mod init zotero-titles
go get github.com/aamoghS/gotero/v3
```

To install the [command line tool](cli.md) as well, run this command.

```sh
go install github.com/aamoghS/gotero/v3/cmd/gotero@latest
```

## Get an API key

The easy way for the command line tool is [`gotero login`](cli.md#login). It gets the key in your browser and remembers it.

A program of your own needs the key and your user ID.

1. Open the [API keys page](https://www.zotero.org/settings/keys) on zotero.org and sign in.
2. Create a key. Allow write access only if your program writes to the library.
3. Note your numeric user ID, which the same page shows.

Set the key and the ID as environment variables, so that the key stays out of your source code.

```sh
export ZOTERO_API_KEY=your-key
export ZOTERO_USER_ID=1234567
```

In PowerShell, set them this way.

```powershell
$env:ZOTERO_API_KEY = "your-key"
$env:ZOTERO_USER_ID = "1234567"
```

## Write the first program

Save this code as `main.go`.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/aamoghS/gotero/v3"
)

func main() {
	ctx := context.Background()
	lib := gotero.Library{Type: gotero.UserLibrary, ID: os.Getenv("ZOTERO_USER_ID")}
	c, err := gotero.New(lib, os.Getenv("ZOTERO_API_KEY"))
	if err != nil {
		log.Fatal(err)
	}

	page, err := c.Top(&gotero.Params{Limit: 10}).Page(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("top-level items:", page.TotalResults)
	for _, item := range page.Items {
		fmt.Println(item.Key, item.Data.Title)
	}
}
```

Run it.

```sh
go run .
```

You see the number of top-level items in your library, then the key and title of up to ten of them. If `ZOTERO_USER_ID` is not set, the program stops with `zotero: user library ID is empty`.

## Choose a library

A `Client` talks to one library. Use `gotero.UserLibrary` for a personal library and `gotero.GroupLibrary` for a group library. The `ID` is the numeric user ID or group ID. The API key can be empty for public libraries.

```go
c, err := gotero.New(gotero.Library{Type: gotero.GroupLibrary, ID: "123456"}, apiKey)
if err != nil {
	return err
}
```

`New` returns an error for an unknown library type, an ID that is empty, `.`, or `..`, or a base URL that is not `http` or `https`. A `Client` is safe for concurrent use.

## Client options

Pass options to `New` after the API key.

| Option | Effect |
| --- | --- |
| `WithLocal()` | Read from Zotero desktop. See [Zotero desktop local API](local-api.md). |
| `WithLocalKey(key)` | Read and write through Zotero desktop. |
| `WithHTTPClient(hc)` | Send requests with your `*http.Client`. The client wraps its transport, so the API key goes only to the API host. |
| `WithBaseURL(u)` | Replace the API root, for proxies and tests. |
| `WithMaxRetries(n)` | Retry a 429 or 503 response up to `n` times. The default is 3. |
| `WithConcurrency(n)` | Set how many pages `All` fetches at once and how many files `UploadAttachments` sends at once. The default is 4. A value of 1 turns parallel work off. |
| `WithUserAgent(ua)` | Set the `User-Agent` header. The default is `gotero/3`. |
| `WithLogger(l)` | Send client logs to a `*slog.Logger`. The default discards them. |

```go
c, err := gotero.New(
	gotero.Library{Type: gotero.GroupLibrary, ID: "123456"},
	apiKey,
	gotero.WithConcurrency(8),
	gotero.WithLogger(slog.New(slog.NewTextHandler(os.Stderr, nil))),
)
if err != nil {
	return err
}
```

Without `WithHTTPClient`, a request fails when no response headers arrive within one minute.

## Next steps

- [Read a library](reading.md)
- [Write to a library](writing.md)
- [Handle errors](errors.md)
