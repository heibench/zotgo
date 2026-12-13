package zotero

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// AuthorizeTimeout bounds how long Authorize waits for the user to answer
// Zotero's approval modal. It is far longer than a normal request because a
// person has to click Allow or Deny.
const AuthorizeTimeout = 2 * time.Minute

// writeOptions configures a single mutating request.
type writeOptions struct {
	// body is the JSON request body, or nil for a bodyless write (DELETE).
	body []byte
	// ifUnmodifiedSince, when non-nil, sends If-Unmodified-Since-Version — the
	// optimistic-concurrency precondition the local write API requires.
	ifUnmodifiedSince *int
	// keyless omits the local API key. Only /api/local/authorize sets it: that is
	// how the key is obtained, so it cannot require one. A keyless request is the
	// mint/bootstrap path and is exempt from write authorization.
	keyless bool
	// operation and library identify the write for the WriteAuthorizer. Every
	// non-keyless write sets them, so authority is checked before any network I/O.
	operation Operation
	library   LibraryRef
	// timeout overrides the client's default for this request (0 = default).
	timeout time.Duration
}

// writeRequest performs a mutating request against the local endpoint, applying
// the cached Zotero-Server-ID, the local API key, and any version precondition,
// then maps the write-specific status codes onto the error taxonomy. It returns
// the status and body for the caller to interpret on success (2xx).
func (c *Client) writeRequest(ctx context.Context, method, path string, opts writeOptions) (int, []byte, error) {
	// Authorize before any network I/O, so a denial is free and fails closed. The
	// keyless mint/bootstrap path (/api/local/authorize) carries no operation and
	// is exempt — it is how write authority is obtained in the first place.
	if !opts.keyless {
		if err := c.authorizeWrite(opts.operation, opts.library); err != nil {
			return 0, nil, err
		}
	}
	// Every write must echo Zotero-Server-ID (428 without it). Bootstrap it here
	// rather than in the caller, so a write works even when no prior read or
	// Authorize populated the cache — e.g. a fresh process reusing a stored key.
	if err := c.ensureServerID(ctx); err != nil {
		return 0, nil, err
	}

	var body io.Reader
	if opts.body != nil {
		body = bytes.NewReader(opts.body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.profile.BaseURL+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Zotero-API-Version", "3")
	if opts.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if id := c.ServerID(); id != "" {
		req.Header.Set("Zotero-Server-ID", id)
	}
	if !opts.keyless {
		c.mu.RLock()
		key := c.localKey
		c.mu.RUnlock()
		if key != "" {
			req.Header.Set("Zotero-API-Key", key)
		}
	}
	if opts.ifUnmodifiedSince != nil {
		req.Header.Set("If-Unmodified-Since-Version", strconv.Itoa(*opts.ifUnmodifiedSince))
	}

	httpClient := c.http
	if opts.timeout > 0 {
		cp := *c.http
		cp.Timeout = opts.timeout
		httpClient = &cp
	}

	// A request the transport has written may have been applied even when no
	// response follows, so its failure is an unknown outcome, not a transport
	// fault: a retry could duplicate the write. "Written" means serialized to the
	// connection, which leans toward "unknown" when a buffered write then fails.
	// The keyless authorize request is exempt: it changes no library, and an
	// unanswered prompt is safe to retry.
	var wrote atomic.Bool
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				wrote.Store(true)
			}
		},
	}))
	resp, err := httpClient.Do(req)
	if err != nil {
		classified := classifyTransport(ctx, err)
		if wrote.Load() && !opts.keyless && errors.Is(classified, ErrTransport) {
			return 0, nil, fmt.Errorf("%w: the request was sent but no response came: %v", ErrWriteOutcomeUnknown, err)
		}
		return 0, nil, classified
	}
	defer resp.Body.Close()
	c.captureServerID(resp.Header)
	respBody, readErr := io.ReadAll(resp.Body)

	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return resp.StatusCode, respBody, ErrWriteUnauthorized
	case http.StatusPreconditionRequired:
		return resp.StatusCode, respBody, ErrPreconditionRequired
	case http.StatusPreconditionFailed:
		return resp.StatusCode, respBody, ErrPreconditionFailed
	}
	if readErr != nil {
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp.StatusCode, nil, fmt.Errorf("%w: reading successful write response: %v", ErrWriteOutcomeUnknown, readErr)
		}
		return resp.StatusCode, nil, readErr
	}
	return resp.StatusCode, respBody, nil
}

// ensureServerID makes sure a Zotero-Server-ID has been captured, since writes
// require it. A single GET of the API root is enough — every response on a
// write-capable build carries the header.
func (c *Client) ensureServerID(ctx context.Context) error {
	if c.ServerID() != "" {
		return nil
	}
	_, _, err := c.do(ctx, "/api/", nil)
	return err
}

// RequireWriteCapability confirms this endpoint can accept writes before the CLI
// prompts, authorizes, or issues one. On the local endpoint the write API
// announces itself with a Zotero-Server-ID header on every response
// (zotero/zotero#5015); a single GET bootstraps it, and its absence means the
// build predates writes. It returns ErrWriteUnsupported in that case, so a write
// fails early with an actionable reason instead of a late, opaque 404. The web
// endpoint has no such probe; its write grants are reported by doctor.
func (c *Client) RequireWriteCapability(ctx context.Context) error {
	if c.profile.Kind != EndpointLocal {
		return nil
	}
	if err := c.ensureServerID(ctx); err != nil {
		return err
	}
	if c.ServerID() == "" {
		return ErrWriteUnsupported
	}
	return nil
}

// authorizeResponse is Zotero's reply to POST /api/local/authorize.
type authorizeResponse struct {
	Key      string `json:"key"`
	Remember bool   `json:"remember"`
	Denied   bool   `json:"denied"`
}

// Authorize obtains a local API key for writes by asking Zotero to prompt the
// user; appName is shown in the modal. On approval it stores the key for
// subsequent writes and reports whether Zotero will remember it (persistent) or
// granted single-use access. Only the local endpoint supports it.
//
// It returns ErrAuthorizeDenied if the user declines. The key is never logged.
func (c *Client) Authorize(ctx context.Context, appName string) (remember bool, err error) {
	if c.profile.Kind != EndpointLocal {
		return false, fmt.Errorf("authorize is only available on the local endpoint")
	}

	reqBody, err := json.Marshal(map[string]string{"appName": appName})
	if err != nil {
		return false, err
	}
	status, respBody, err := c.writeRequest(ctx, http.MethodPost, "/api/local/authorize", writeOptions{
		body:    reqBody,
		keyless: true,
		timeout: AuthorizeTimeout,
	})
	if err != nil {
		return false, err
	}

	switch status {
	case http.StatusOK:
		var out authorizeResponse
		if err := json.Unmarshal(respBody, &out); err != nil {
			return false, err
		}
		if out.Key == "" {
			return false, fmt.Errorf("authorize succeeded but returned no key")
		}
		c.mu.Lock()
		c.localKey = out.Key
		c.mu.Unlock()
		return out.Remember, nil
	case http.StatusForbidden:
		return false, ErrAuthorizeDenied
	default:
		return false, StatusError{StatusCode: status, Body: snippet(respBody)}
	}
}

// HasLocalKey reports whether the client holds a local API key for writes.
func (c *Client) HasLocalKey() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.localKey != ""
}

// SetLocalKey installs a previously obtained (remembered) local API key, so a
// caller that persisted one need not re-prompt.
func (c *Client) SetLocalKey(key string) {
	c.mu.Lock()
	c.localKey = key
	c.mu.Unlock()
}

// LocalKey returns the client's local API key, for a caller that wants to
// persist a freshly authorized one. Empty when none is held.
func (c *Client) LocalKey() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.localKey
}

// LibraryVersion returns the library's current clientVersion, read from the
// Last-Modified-Version header of a cheap list request. Bulk writes and deletes
// use it as If-Unmodified-Since-Version. Single-object PATCH requests must use
// that object's version instead.
func (c *Client) LibraryVersion(ctx context.Context, lib LibraryRef) (int, error) {
	_, page, err := c.Items(ctx, lib, ItemsOptions{Limit: 1})
	if err != nil {
		return 0, err
	}
	v, err := strconv.Atoi(page.LastModifiedVersion)
	if err != nil {
		return 0, fmt.Errorf("library version %q is not a number: %w", page.LastModifiedVersion, err)
	}
	return v, nil
}

// MaxWriteObjects is the most objects the local write API accepts in one batch
// (MAX_WRITE_OBJECTS upstream).
const MaxWriteObjects = 50

// WriteResult is the outcome of a batch write, mirroring the Web API v3 shape
// the local endpoint reuses: objects that were written, ones left unchanged
// because they already matched, and ones that failed, each keyed by the object's
// index in the request.
type WriteResult struct {
	Successful map[string]Envelope     `json:"successful"`
	Unchanged  map[string]string       `json:"unchanged"`
	Failed     map[string]WriteFailure `json:"failed"`
}

// KeyWriteResult decodes only created keys, so callers that need no returned
// object data are not coupled to unrelated Zotero envelope fields.
type KeyWriteResult struct {
	Successful map[string]string
	Unchanged  map[string]string
	Failed     map[string]WriteFailure
}

// WriteFailure explains why one object in a batch was rejected.
type WriteFailure struct {
	Key     string `json:"key"`
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Ok reports whether every object in the batch was accepted.
func (r WriteResult) Ok() bool { return len(r.Failed) == 0 }

// FirstFailure returns a representative failure, or the zero value when none.
func (r WriteResult) FirstFailure() WriteFailure {
	for _, f := range r.Failed {
		return f
	}
	return WriteFailure{}
}

func parseWriteResult(body []byte) (WriteResult, error) {
	var r WriteResult
	if err := json.Unmarshal(body, &r); err != nil {
		return WriteResult{}, fmt.Errorf("parsing write response: %w", err)
	}
	return r, nil
}

func parseKeyWriteResult(body []byte) (KeyWriteResult, error) {
	var response struct {
		Successful map[string]json.RawMessage `json:"successful"`
		Unchanged  map[string]string          `json:"unchanged"`
		Failed     map[string]WriteFailure    `json:"failed"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return KeyWriteResult{}, fmt.Errorf("parsing key write response: %w", err)
	}
	result := KeyWriteResult{
		Successful: make(map[string]string, len(response.Successful)),
		Unchanged:  response.Unchanged,
		Failed:     response.Failed,
	}
	for index, raw := range response.Successful {
		var object struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(raw, &object); err != nil {
			return KeyWriteResult{}, fmt.Errorf("parsing successful write response %q: %w", index, err)
		}
		if object.Key == "" {
			return KeyWriteResult{}, fmt.Errorf("successful write response %q has no key", index)
		}
		result.Successful[index] = object.Key
	}
	return result, nil
}

// MaxDeleteObjects is the most keys accepted in one multi-delete (upstream
// MAX_DELETE_OBJECTS).
const MaxDeleteObjects = 50

// writeBatch POSTs a batch of JSON objects to a collection route and parses the
// shared Web-v3 write response. Batch creation carries no version precondition —
// there is nothing prior to guard — which the server treats as optional here.
func (c *Client) writeBatch(ctx context.Context, op Operation, lib LibraryRef, path string, objs []json.RawMessage) (WriteResult, error) {
	if len(objs) == 0 {
		return WriteResult{}, nil
	}
	body, err := c.writeBatchResponse(ctx, op, lib, path, objs)
	if err != nil {
		return WriteResult{}, err
	}
	return parseWriteResult(body)
}

func (c *Client) writeBatchResponse(ctx context.Context, op Operation, lib LibraryRef, path string, objs []json.RawMessage) ([]byte, error) {
	if len(objs) == 0 {
		return nil, nil
	}
	if len(objs) > MaxWriteObjects {
		return nil, fmt.Errorf("%d objects exceeds the %d-object write limit", len(objs), MaxWriteObjects)
	}
	body, err := json.Marshal(objs)
	if err != nil {
		return nil, fmt.Errorf("encode write batch: %w", err)
	}
	status, respBody, err := c.writeRequest(ctx, http.MethodPost, path, writeOptions{body: body, operation: op, library: lib})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, StatusError{StatusCode: status, Body: snippet(respBody)}
	}
	return respBody, nil
}

// patchObject applies a partial update to one object. Single-object writes
// require the version precondition, so ifUnmodifiedSince guards against a
// concurrent edit (412 → ErrPreconditionFailed). Success is 204.
func (c *Client) patchObject(ctx context.Context, op Operation, lib LibraryRef, path string, patch json.RawMessage, ifUnmodifiedSince int) error {
	status, body, err := c.writeRequest(ctx, http.MethodPatch, path, writeOptions{
		body:              patch,
		ifUnmodifiedSince: &ifUnmodifiedSince,
		operation:         op,
		library:           lib,
	})
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return StatusError{StatusCode: status, Body: snippet(body)}
	}
	return nil
}

// putObject overwrites one object with a complete representation (PUT). Unlike
// patchObject, fields absent from body are reset to their defaults, so the
// caller must send the whole object. Version-guarded; success is 204.
func (c *Client) putObject(ctx context.Context, op Operation, lib LibraryRef, path string, body json.RawMessage, ifUnmodifiedSince int) error {
	status, respBody, err := c.writeRequest(ctx, http.MethodPut, path, writeOptions{
		body:              body,
		ifUnmodifiedSince: &ifUnmodifiedSince,
		operation:         op,
		library:           lib,
	})
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return StatusError{StatusCode: status, Body: snippet(respBody)}
	}
	return nil
}

// deleteByQuery issues a version-guarded DELETE whose targets are named in the
// query string (itemKey=/collectionKey=/tag=). Success is 204.
func (c *Client) deleteByQuery(ctx context.Context, op Operation, lib LibraryRef, path string, q url.Values, ifUnmodifiedSince int) error {
	status, body, err := c.writeRequest(ctx, http.MethodDelete, path+"?"+q.Encode(), writeOptions{
		ifUnmodifiedSince: &ifUnmodifiedSince,
		operation:         op,
		library:           lib,
	})
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return StatusError{StatusCode: status, Body: snippet(body)}
	}
	return nil
}

// CreateItems creates items from their JSON representations (itemType plus
// fields) in one batch write.
func (c *Client) CreateItems(ctx context.Context, op Operation, lib LibraryRef, items []json.RawMessage) (WriteResult, error) {
	return c.writeBatch(ctx, op, lib, c.profile.LibraryPrefix(lib)+"/items", items)
}

// CreateItemsReturningKeys creates items while decoding only generated keys.
func (c *Client) CreateItemsReturningKeys(ctx context.Context, op Operation, lib LibraryRef, items []json.RawMessage) (KeyWriteResult, error) {
	if len(items) == 0 {
		return KeyWriteResult{}, nil
	}
	body, err := c.writeBatchResponse(ctx, op, lib, c.profile.LibraryPrefix(lib)+"/items", items)
	if err != nil {
		return KeyWriteResult{}, err
	}
	result, err := parseKeyWriteResult(body)
	if err != nil {
		return KeyWriteResult{}, fmt.Errorf("%w: %v", ErrWriteOutcomeUnknown, err)
	}
	return result, nil
}

// PatchItem applies a partial update (a JSON object of fields to change) to one
// item. It backs item.patch as well as tag.add/tag.remove, which edit the item's
// tags array — so the caller names the operation.
func (c *Client) PatchItem(ctx context.Context, op Operation, lib LibraryRef, key string, patch json.RawMessage, ifUnmodifiedSince int) error {
	return c.patchObject(ctx, op, lib, c.profile.LibraryPrefix(lib)+"/items/"+url.PathEscape(key), patch, ifUnmodifiedSince)
}

// ReplaceItem overwrites one item with a complete JSON representation (PUT).
// Fields absent from full are reset to their defaults — unlike PatchItem, which
// leaves them — so the caller must send the whole object. One field is verified
// to behave otherwise against the local API: an omitted "tags" is preserved
// rather than cleared, so a caller that means to strip tags must send
// "tags": []. (Omitted "collections" is cleared, like ordinary fields.)
func (c *Client) ReplaceItem(ctx context.Context, op Operation, lib LibraryRef, key string, full json.RawMessage, ifUnmodifiedSince int) error {
	return c.putObject(ctx, op, lib, c.profile.LibraryPrefix(lib)+"/items/"+url.PathEscape(key), full, ifUnmodifiedSince)
}

// DeleteItems removes items by key in one request (itemKey=…).
func (c *Client) DeleteItems(ctx context.Context, op Operation, lib LibraryRef, keys []string, ifUnmodifiedSince int) error {
	if len(keys) == 0 {
		return nil
	}
	if len(keys) > MaxDeleteObjects {
		return fmt.Errorf("%d keys exceeds the %d-object delete limit", len(keys), MaxDeleteObjects)
	}
	return c.deleteByQuery(ctx, op, lib, c.profile.LibraryPrefix(lib)+"/items", url.Values{"itemKey": {strings.Join(keys, ",")}}, ifUnmodifiedSince)
}

// CreateCollections creates collections ({name, parentCollection}) in one batch.
func (c *Client) CreateCollections(ctx context.Context, op Operation, lib LibraryRef, cols []json.RawMessage) (WriteResult, error) {
	return c.writeBatch(ctx, op, lib, c.profile.LibraryPrefix(lib)+"/collections", cols)
}

// PatchCollection applies a partial update to one collection. It backs
// collection.rename ({"name":…}) and collection.move ({"parentCollection":…}),
// so the caller names the operation.
func (c *Client) PatchCollection(ctx context.Context, op Operation, lib LibraryRef, key string, patch json.RawMessage, ifUnmodifiedSince int) error {
	return c.patchObject(ctx, op, lib, c.profile.LibraryPrefix(lib)+"/collections/"+url.PathEscape(key), patch, ifUnmodifiedSince)
}

// DeleteCollections removes collections by key (collectionKey=…). Deleting a
// collection does not delete its items.
func (c *Client) DeleteCollections(ctx context.Context, op Operation, lib LibraryRef, keys []string, ifUnmodifiedSince int) error {
	if len(keys) == 0 {
		return nil
	}
	if len(keys) > MaxDeleteObjects {
		return fmt.Errorf("%d keys exceeds the %d-object delete limit", len(keys), MaxDeleteObjects)
	}
	return c.deleteByQuery(ctx, op, lib, c.profile.LibraryPrefix(lib)+"/collections", url.Values{"collectionKey": {strings.Join(keys, ",")}}, ifUnmodifiedSince)
}

// DeleteTags removes tags from the whole library by name (tag=a||b||…),
// stripping each from every item. Names are joined with "||" as the API expects.
func (c *Client) DeleteTags(ctx context.Context, op Operation, lib LibraryRef, names []string, ifUnmodifiedSince int) error {
	if len(names) == 0 {
		return nil
	}
	if len(names) > MaxDeleteObjects {
		return fmt.Errorf("%d tags exceeds the %d-tag delete limit", len(names), MaxDeleteObjects)
	}
	return c.deleteByQuery(ctx, op, lib, c.profile.LibraryPrefix(lib)+"/tags", url.Values{"tag": {strings.Join(names, "||")}}, ifUnmodifiedSince)
}
