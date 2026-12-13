package zotero

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
)

// Health is a snapshot of whether zotgo can reach the active endpoint and what
// it may do there. Some fields describe only one endpoint kind; which apply is
// fixed by Endpoint.Kind.
type Health struct {
	// Endpoint identifies what was probed: its kind and address.
	Endpoint Profile
	// Reachable is the liveness signal both endpoints share: something at the base
	// URL answered over HTTP — locally the connector ping got a response, on the
	// Web API any response (even one rejecting the key).
	Reachable bool

	// Local endpoint only.
	//
	// ZoteroRunning is true when the ping was answered by Zotero itself: the
	// response carries X-Zotero-Version, which Zotero 7+ puts on every response.
	// Unresponsive is true when something accepted the connection but sent no
	// answer: it timed out or hung up. ProbeError holds a failure that is neither
	// that nor a refused dial, such as an unsupported URL scheme, a TLS mismatch
	// or an unreachable proxy, which says nothing about what listens at the base
	// URL. With none of these set and Reachable false, nothing accepted a
	// connection at all. Proxy is the HTTP proxy the ping went through, as
	// scheme://host, or empty when it went direct. ZoteroVersion is Zotero's reported
	// version. LocalAPIEnabled is true when the Local API serves protected routes
	// rather than 403 "Local API is not enabled".
	ZoteroRunning   bool
	Unresponsive    bool
	ProbeError      string
	Proxy           string
	ZoteroVersion   string
	LocalAPIEnabled bool
	// ServerID is the Zotero-Server-ID header the Local API returns on every
	// response once it has the local write API (zotero/zotero#5015). Its presence
	// is the probe signal that this Zotero build supports writes; empty on builds
	// that predate the write endpoints.
	ServerID string

	// Web endpoint only.
	//
	// KeyValid is true when /keys/current accepted the API key and it resolves to
	// a user. WebUserID is that user's id.
	KeyValid  bool
	WebUserID int64
	// webKey carries the key's access grants for capability derivation. Kept
	// unexported: it is a probe detail, and the credential's grants are not part
	// of the machine-output contract. Nil for the local endpoint.
	webKey *WebKey

	// SchemaVersion and APIVersion are reported by either endpoint on a
	// successful protected read.
	SchemaVersion string
	APIVersion    string
}

// Ready reports whether the active endpoint is usable for reads: locally, that
// Zotero is running and its Local API is enabled; on the Web API, that the key
// is valid and grants some library read access.
func (h Health) Ready() bool {
	if h.Endpoint.Kind == EndpointWeb {
		return h.KeyValid && h.Supports(CapabilityRead)
	}
	return h.ZoteroRunning && h.LocalAPIEnabled
}

// CheckHealth probes the active endpoint and returns a Health snapshot. It never
// returns an error: an unreachable or misconfigured endpoint is a normal,
// renderable result, not a failure of the probe.
func (c *Client) CheckHealth(ctx context.Context) Health {
	if c.profile.Kind == EndpointWeb {
		return c.checkWeb(ctx)
	}
	return c.checkLocal(ctx)
}

// checkLocal probes a running desktop Zotero with two always-safe requests:
//
//   - GET /connector/ping — never gated; establishes liveness and version.
//   - GET /api/users/0/items?limit=1 — a protected Local API route that returns
//     200 when the API is enabled and 403 when the pref is off.
func (c *Client) checkLocal(ctx context.Context) Health {
	h := Health{Endpoint: c.profile}

	// Liveness + version. The connector ping is never gated by any pref. Its
	// failure is sorted by what is known to have happened, not by the error's
	// type: only a refused connection, with no proxy in between, means nothing is
	// listening; only a connection that then timed out or was closed means
	// something is listening and did not answer. Anything else (a dial that timed
	// out, a DNS failure, a TLS mismatch, a proxy refusing) is reported as itself.
	h.Proxy = proxyFor(c.profile.BaseURL)
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{
		ConnectDone: func(_, _ string, err error) {
			if err == nil {
				connected.Store(true)
			}
		},
	}
	resp, err := c.get(httptrace.WithClientTrace(ctx, trace), "/connector/ping")
	if err != nil {
		h.Unresponsive, h.ProbeError = classifyPing(err, connected.Load(), h.Proxy != "")
		return h
	}
	h.Reachable = true
	h.ZoteroVersion = resp.Header.Get("X-Zotero-Version")
	resp.Body.Close()
	if h.ZoteroVersion == "" {
		// Something answered, but not as Zotero: Zotero puts X-Zotero-Version on
		// every response it sends, whatever the status.
		return h
	}
	h.ZoteroRunning = true

	// Local API enabled? A protected route 403s when httpServer.localAPI is off.
	resp, err = c.get(ctx, "/api/users/0/items?limit=1")
	if err != nil {
		return h
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		h.LocalAPIEnabled = true
		h.SchemaVersion = resp.Header.Get("Zotero-Schema-Version")
		h.APIVersion = resp.Header.Get("Zotero-API-Version")
		// Present only on builds with the local write API (zotero/zotero#5015).
		h.ServerID = resp.Header.Get("Zotero-Server-ID")
	case http.StatusForbidden:
		h.LocalAPIEnabled = false
	}
	return h
}

// checkWeb probes the Web API with a single GET /keys/current: the server is
// always up, so the meaningful question is whether the key is accepted. A
// response — even a 403 — proves reachability; a 200 that names a user proves
// the key, and its body carries the grants that drive capability reporting.
func (c *Client) checkWeb(ctx context.Context) Health {
	h := Health{Endpoint: c.profile}

	resp, err := c.get(ctx, "/keys/current")
	if err != nil {
		return h
	}
	defer resp.Body.Close()
	h.Reachable = true
	h.SchemaVersion = resp.Header.Get("Zotero-Schema-Version")
	h.APIVersion = resp.Header.Get("Zotero-API-Version")

	if resp.StatusCode == http.StatusOK {
		var k WebKey
		if err := json.NewDecoder(resp.Body).Decode(&k); err == nil && k.UserID != 0 {
			h.KeyValid = true
			h.WebUserID = k.UserID
			h.webKey = &k
		}
	}
	return h
}

// classifyPing sorts a failed ping. A refused dial with no proxy in between is
// the only proof that nothing listens (both results zero); a connection that
// then got no answer is unresponsive; anything else is a probe error, reported
// with its text.
func classifyPing(err error, connected, proxied bool) (unresponsive bool, probeError string) {
	switch {
	case !connected && !proxied && isRefused(err):
		return false, ""
	case connected && noAnswer(err):
		return true, ""
	default:
		return false, err.Error()
	}
}

// noAnswer reports whether a request on an established connection got no
// response: the client timed out waiting, or the peer closed or reset the
// connection, which surfaces as a failed read on every platform.
func noAnswer(err error) bool {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "read" {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// proxyFor returns the proxy a request to baseURL goes through, as
// scheme://host so no credentials in it are shown, or "" when it goes direct.
// It reads the same environment http.DefaultTransport does.
func proxyFor(baseURL string) string {
	req, err := http.NewRequest(http.MethodGet, baseURL, nil)
	if err != nil {
		return ""
	}
	u, err := http.ProxyFromEnvironment(req)
	if err != nil || u == nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
