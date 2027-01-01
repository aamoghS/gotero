---
layout: page
sidebar: false
pageClass: home-page
title: gotero
titleTemplate: false
---

<div class="vp-doc home">
<div class="intro">

# gotero

Go client and command line tool for the [Zotero Web API v3](https://www.zotero.org/support/dev/web_api/v3/start).

```sh
go get github.com/aamoghS/gotero/v3
```

<p class="meta">Go 1.27 or later. Standard library only.</p>

</div>
<div class="example">

```go
ctx := context.Background()

lib := gotero.Library{
	Type: gotero.GroupLibrary,
	ID:   "123456",
}
key := os.Getenv("ZOTERO_API_KEY")
c, err := gotero.New(lib, key)
if err != nil {
	log.Fatal(err)
}

for item, err := range c.Top(nil).All(ctx) {
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(item.Data.Title)
}
```

</div>
<div class="pages">

- [Getting started](getting-started.md) install, API key, client options
- [Reading](reading.md) lists, parameters, conditional reads, sync, schema
- [Writing](writing.md) create, update, delete, collections, settings
- [Files](files.md) download, upload, export
- [Zotero desktop](local-api.md) local API, keys
- [My Publications](publications.md) find your papers, add them, keep them in sync
- [Errors](errors.md) sentinels, rate limits, retries
- [Command line](cli.md) commands, flags, exit status
- [Zotero plugin](plugin.md) add your papers to My Publications
- [Contributing](contributing.md) layout, checks, releases

</div>
</div>
