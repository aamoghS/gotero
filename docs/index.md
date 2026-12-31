# gotero documentation

gotero is a Go client for the [Zotero Web API v3](https://www.zotero.org/support/dev/web_api/v3/start), with a command line tool. It works with user libraries, group libraries, and the local API of Zotero desktop. It uses only the standard library.

The documentation has the parts below. Each part has its own page.

## Getting started

[Getting started](getting-started.md) covers how to install the library, get an API key, and run a first program. It also lists the client options.

## Reading a library

[Reading a library](reading.md) covers lists, query parameters, single objects, conditional reads, versions and sync, and the item schema.

## Writing to a library

[Writing to a library](writing.md) covers how to create, update, replace, and delete objects. It also covers write results, version checks, tags, collections, saved searches, settings, and full text.

## Files

[Files](files.md) covers attachment downloads, uploads, and the PDF export of a collection.

## Zotero desktop

[Zotero desktop local API](local-api.md) covers reads and writes through the Zotero app on your computer, and the rules for local keys.

## Errors and rate limits

[Errors](errors.md) covers the error values, rate limits, retries, and how the client protects API keys.

## Command line tool

[Command line tool](cli.md) lists every command, flag, and environment variable.

## Contributing

[Contributing](contributing.md) covers the repository layout, the checks to run, and how to release.

## Source and package reference

- [Package reference on pkg.go.dev](https://pkg.go.dev/github.com/aamoghS/gotero/v3)
- [Source code on GitHub](https://github.com/aamoghS/gotero)
- [Issue tracker](https://github.com/aamoghS/gotero/issues)
