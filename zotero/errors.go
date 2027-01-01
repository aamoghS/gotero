package zotero

import (
	"errors"
	"fmt"
	"net/http"
)

// Sentinel errors for Zotero API failure statuses. Match them with errors.Is.
// ErrNotModified is the answer to a conditional read, see
// Params.IfModifiedSinceVersion, rather than a failure.
var (
	ErrNotModified          = errors.New("zotero: not modified since the given version")
	ErrBadRequest           = errors.New("zotero: bad request")
	ErrUnauthorized         = errors.New("zotero: unauthorized (missing or unknown key)")
	ErrForbidden            = errors.New("zotero: forbidden")
	ErrNotFound             = errors.New("zotero: not found")
	ErrConflict             = errors.New("zotero: conflict")
	ErrPreconditionFailed   = errors.New("zotero: precondition failed (library or object version changed)")
	ErrRequestTooLarge      = errors.New("zotero: request entity too large")
	ErrPreconditionRequired = errors.New("zotero: precondition required (version header missing)")
	ErrTooManyRequests      = errors.New("zotero: too many requests")
	ErrServiceUnavailable   = errors.New("zotero: service unavailable")
)

// Errors raised by the client before any request is sent.
var (
	ErrReadOnly      = errors.New("zotero: library is read-only in local mode without WithLocalKey")
	ErrNotUserLib    = errors.New("zotero: operation requires a user library")
	ErrNoStoredFile  = errors.New("zotero: attachment has no stored file")
	errMissingHeader = errors.New("zotero: response has no Total-Results header")
)

var statusSentinels = map[int]error{
	http.StatusNotModified:           ErrNotModified,
	http.StatusBadRequest:            ErrBadRequest,
	http.StatusUnauthorized:          ErrUnauthorized,
	http.StatusForbidden:             ErrForbidden,
	http.StatusNotFound:              ErrNotFound,
	http.StatusConflict:              ErrConflict,
	http.StatusPreconditionFailed:    ErrPreconditionFailed,
	http.StatusRequestEntityTooLarge: ErrRequestTooLarge,
	http.StatusPreconditionRequired:  ErrPreconditionRequired,
	http.StatusTooManyRequests:       ErrTooManyRequests,
	http.StatusServiceUnavailable:    ErrServiceUnavailable,
}

// APIError is returned for any non-2xx response. Body holds at most the first
// 4 KiB of the response.
type APIError struct {
	StatusCode int
	Method     string
	URL        string
	Body       string
}

// Error returns the method, URL, status, and any truncated response body.
func (e *APIError) Error() string {
	msg := fmt.Sprintf("zotero: %s %s: %d %s", e.Method, e.URL, e.StatusCode, http.StatusText(e.StatusCode))
	if e.Body != "" {
		msg += ": " + e.Body
	}
	return msg
}

// Is reports whether target is the sentinel for e's status, or an *APIError
// with the same status.
func (e *APIError) Is(target error) bool {
	if s, ok := statusSentinels[e.StatusCode]; ok && target == s {
		return true
	}
	other, ok := target.(*APIError)
	return ok && other.StatusCode == e.StatusCode
}
