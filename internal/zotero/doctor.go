package zotero

import (
	"context"
	"encoding/json"
	"errors"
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
	// Unresponsive is true when something accepted the connection and no HTTP
	// response byte came back before the client timed out. ProbeError holds any
	// failure that is neither that nor a refused dial, such as a hang-up, an
	// unsupported URL scheme, a rejected TLS handshake, a response that is not
	// HTTP or a proxy refusing, reported with its error text. Connected records
	// whether the ping's connection was made, so a probe error can say whether
	// anything was reached. With none of these set and Reachable false, nothing accepted a
	// connection at all. Proxy is the HTTP proxy the ping went through, as
	// scheme://host, or empty when it went direct. ZoteroVersion is Zotero's reported
	// version. LocalAPIEnabled is true when the Local API serves protected routes
	// rather than 403 "Local API is not enabled".
	ZoteroRunning   bool
	Unresponsive    bool
	ProbeError      string
	Connected       bool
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
	// failure makes only the two claims that are deterministic: a refused
	// connection with no proxy in between means nothing is listening, and a
	// connection made with no HTTP response byte back before the client's timeout
	// means something is listening and did not answer. The ping does not follow
	// redirects: a redirect is an answer, and following one would put a second
	// address's failure under the first's name. Every other failure (a dial that
	// timed out, a DNS failure, a hang-up, a rejected TLS handshake, a response
	// that is not HTTP, a proxy refusing) is reported with its own error.
	h.Proxy = proxyFor(c.profile.BaseURL)
	var connected, answered atomic.Bool
	trace := &httptrace.ClientTrace{
		ConnectDone: func(_, _ string, err error) {
			if err == nil {
				connected.Store(true)
			}
		},
		GotFirstResponseByte: func() { answered.Store(true) },
	}
	ping := *c.http
	ping.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, c.profile.BaseURL+"/connector/ping", nil)
	if err != nil {
		h.ProbeError = err.Error()
		return h
	}
	req.Header.Set("Zotero-API-Version", "3")
	c.auth.authorize(req)
	resp, err := ping.Do(req)
	if err != nil {
		h.Connected = connected.Load()
		h.Unresponsive, h.ProbeError = classifyPing(err, h.Connected && !answered.Load(), h.Proxy != "")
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

// classifyPing sorts a failed ping. silent is true when a connection was made
// and no HTTP response byte came back. A refused dial with no proxy in between is the only
// proof that nothing listens (both results zero); a silent connection that
// ended in a timeout is unresponsive. A hang-up is not counted as unresponsive:
// it surfaces as several different errors depending on timing, so it is
// reported with its text, like every other failure.
func classifyPing(err error, silent, proxied bool) (unresponsive bool, probeError string) {
	var ne net.Error
	switch {
	case !proxied && isRefused(err):
		return false, ""
	case silent && errors.As(err, &ne) && ne.Timeout():
		return true, ""
	default:
		return false, err.Error()
	}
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
