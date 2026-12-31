# Errors

## Match errors

Match a status with `errors.Is`. Get the details of a failed request with `errors.As`.

```go
_, err := c.Item(ctx, "ABCD2345", nil)
if errors.Is(err, gotero.ErrNotFound) {
	log.Println("no such item")
}

var apiErr *gotero.APIError
if errors.As(err, &apiErr) {
	log.Println(apiErr.StatusCode, apiErr.URL, apiErr.Body)
}
```

## Status sentinels

| Sentinel | Status |
| --- | --- |
| `ErrNotModified` | 304. It answers a [conditional read](reading.md#conditional-reads). |
| `ErrBadRequest` | 400 |
| `ErrUnauthorized` | 401 |
| `ErrForbidden` | 403 |
| `ErrNotFound` | 404 |
| `ErrConflict` | 409 |
| `ErrPreconditionFailed` | 412 |
| `ErrRequestTooLarge` | 413 |
| `ErrPreconditionRequired` | 428 |
| `ErrTooManyRequests` | 429 |
| `ErrServiceUnavailable` | 503 |

The client also returns two of these on its own, with no `APIError`. A write of one object with no version gives `ErrPreconditionRequired`. An unknown collection name in `ExportCollection` gives `ErrNotFound`, and so does an unknown root in `AllCollections`.

## Client sentinels

| Sentinel | Cause |
| --- | --- |
| `ErrReadOnly` | A write in local mode without `WithLocalKey` |
| `ErrNotUserLib` | A call to `Publications` or `Groups` on a group library |
| `ErrNoStoredFile` | A call to `Dump` for an item with no stored file |

## APIError

A response with a status outside the 200 range is an `*APIError`. The exception is the file redirect of the local API, which `File` follows itself.

| Field | Contents |
| --- | --- |
| `StatusCode` | The HTTP status |
| `Method` | The HTTP method |
| `URL` | The request URL, with API keys in the path redacted |
| `Body` | Up to the first 4 KiB of the response |

A response body larger than 64 MiB is also an error. The limit does not apply to `File`, which streams.

Multi-object writes report rejected objects in the `WriteResult`, not as an `APIError`. See [write results](writing.md#write-results).

## Rate limits and retries

- The client waits out a `Backoff` header before it sends any further request to the API host.
- The client retries 429 and 503 responses after the time in `Retry-After`. It retries up to 3 times, or the number you set with `WithMaxRetries`.
- Without `Retry-After`, the wait starts at 1 second, doubles each time, and stops at 30 seconds.
- One response can make the client wait for one hour at most. Each retry can wait again, so pass a context with a deadline to limit the whole call.
- All goroutines that share a `Client` share this state.
- A cancelled context ends a wait.
- The client does not retry `AuthorizeLocal`, or a request to the storage host.

## How keys are protected

- The client adds the API key only to requests for the API host. A redirect to another host, such as the storage host of a file download, does not get the key.
- In local mode, the client never sends the zotero.org key. It sends the local key on writes only. See [key rules](local-api.md#key-rules).
- Printing a `Client` with `fmt` or `slog` does not show the key.
- Logs and errors show `REDACTED` instead of a key in a `/keys/` path. A key that you pass to `KeyInfo` is never logged.
- Uploads refuse a storage URL from Zotero that is not `https`, unless the client itself uses plain `http`.

`LocalKey.Key` and `KeyInfo.Key` are plain strings. Do not log those values.

[Documentation index](index.md)
