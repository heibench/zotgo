package zotero

import (
	"errors"
	"fmt"
)

var (
	// ErrZoteroDown means the dial failed: the connection was refused, or the
	// host could not be reached or resolved. Nothing was reached at the address.
	ErrZoteroDown = errors.New("zotero is not running")
	// ErrTransport means the request failed after the dial: no response came,
	// the exchange broke, or a TLS or proxy step failed. Zotero may well be
	// running.
	ErrTransport = errors.New("zotero request failed")
	// ErrBadPagination means Zotero advertised a rel="next" cursor that cannot
	// be followed: no start offset, an unparseable one, or one that does not
	// advance. Following it would loop forever.
	ErrBadPagination = errors.New("zotero returned an unusable pagination cursor")
	// ErrUnsupportedFormat means the requested export format is not one of the
	// Zotero translators zotgo knows how to reassemble across pages.
	ErrUnsupportedFormat = errors.New("unsupported export format")
	// ErrUnmergeableExport means the result spans several pages in a format
	// whose pages cannot be joined into one valid document.
	ErrUnmergeableExport = errors.New("export spans pages that cannot be merged")
	// ErrLocalAPIDisabled means Zotero is running, but the Local API pref is off.
	ErrLocalAPIDisabled = errors.New("zotero local api is disabled")
	// ErrNotFound means Zotero returned 404 for a requested object.
	ErrNotFound = errors.New("zotero object not found")
	// ErrLibraryNotFound means a library selector did not match My Library or a group.
	ErrLibraryNotFound = errors.New("zotero library not found")
	// ErrAmbiguousLibrary means a library selector matched more than one group name.
	ErrAmbiguousLibrary = errors.New("zotero library selector is ambiguous")
	// ErrInvalidAPIKey means the Web API rejected the API key, or it resolved to
	// no user: it is missing, revoked, or wrong.
	ErrInvalidAPIKey = errors.New("zotero web api key is invalid")
	// ErrWriteUnsupported means the local Zotero build has no write API, so a
	// write cannot succeed. Its message is the actionable reason.
	ErrWriteUnsupported = errors.New(LocalWriteUnsupportedReason)
	// ErrAuthorizeDenied means the user declined the local write authorization
	// prompt in Zotero.
	ErrAuthorizeDenied = errors.New("zotero write authorization denied")
	// ErrWriteNotAuthorized means no WriteAuthorizer permitted the write: none was
	// installed (deny-by-default) or the installed one refused without a more
	// specific reason. It is distinct from ErrWriteUnauthorized, which is Zotero's
	// own 401 for a bad key.
	ErrWriteNotAuthorized = errors.New("write not authorized")
	// ErrWriteUnauthorized means a local write was rejected for a missing or
	// consumed local API key (HTTP 401): re-authorize.
	ErrWriteUnauthorized = errors.New("zotero local write not authorized")
	// ErrPreconditionRequired means a required write precondition header was
	// absent (HTTP 428): the Zotero-Server-ID or If-Unmodified-Since-Version.
	ErrPreconditionRequired = errors.New("zotero write precondition required")
	// ErrPreconditionFailed means a write precondition did not hold (HTTP 412):
	// the Zotero-Server-ID no longer matches, or the library changed since the
	// version the write was based on.
	ErrPreconditionFailed = errors.New("zotero write precondition failed")
	// ErrWriteOutcomeUnknown means a mutating request reached Zotero but no
	// usable response came back: a successful response could not be decoded, or
	// none arrived after the request was sent. The write may have landed, so
	// retrying might duplicate data.
	ErrWriteOutcomeUnknown = errors.New("zotero write outcome is unknown")
)

// StatusError preserves an unexpected non-2xx response from Zotero.
type StatusError struct {
	StatusCode int
	Body       string
}

func (e StatusError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("zotero returned HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("zotero returned HTTP %d: %s", e.StatusCode, e.Body)
}
