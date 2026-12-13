package zotero

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// listenSilently returns the address of a socket that completes the TCP
// handshake (the kernel's backlog does that) but never reads or answers.
func listenSilently(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	return "http://" + ln.Addr().String()
}

// listenAndHangUp returns the address of a socket that accepts each connection
// and closes it without a response.
func listenAndHangUp(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	return "http://" + ln.Addr().String()
}

// listenAndSay returns the address of a socket that writes reply to each
// connection and closes it.
func listenAndSay(t *testing.T, reply string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte(reply))
			conn.Close()
		}
	}()
	return "http://" + ln.Addr().String()
}

// listenAndSayThenHold returns the address of a socket that writes reply to
// each connection and then holds it open without another byte.
func listenAndSayThenHold(t *testing.T, reply string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var (
		mu   sync.Mutex
		held []net.Conn
	)
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			c.Close()
		}
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Write([]byte(reply))
			mu.Lock()
			held = append(held, conn)
			mu.Unlock()
		}
	}()
	return "http://" + ln.Addr().String()
}

// The three ways the ping can fail to find Zotero, from #151, each against a
// real stand-in. None of them is "Zotero not running" unless nothing accepted
// the connection, and none of them is "Zotero running".
func TestCheckHealth_PingClassification(t *testing.T) {
	refused := httptest.NewServer(http.NewServeMux())
	refusedURL := refused.URL
	refused.Close()

	notFound := httptest.NewServer(http.NotFoundHandler())
	defer notFound.Close()

	closedTarget := httptest.NewServer(http.NewServeMux())
	closedTargetURL := closedTarget.URL
	closedTarget.Close()
	redirect := httptest.NewServer(http.RedirectHandler(closedTargetURL+"/", http.StatusFound))
	defer redirect.Close()

	// A 200 to the ping, but without the header Zotero puts on every response.
	unsigned := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("Zotero is running"))
	}))
	defer unsigned.Close()

	for _, c := range []struct {
		name         string
		url          string
		reachable    bool
		unresponsive bool
		probeError   bool
		reason       string
	}{
		// Its address is taken in the loop, after every stand-in below is
		// listening: a port closed here could be handed to one of them.
		{"nothing listening", "", false, false, false, "nothing accepted a connection"},
		{"accepts, never answers", listenSilently(t), false, true, false, "something is listening but did not answer"},
		// A hang-up is reported with its error, not as unresponsive: it surfaces
		// as EOF, a failed read or "server closed idle connection" by timing.
		{"accepts, hangs up", listenAndHangUp(t), false, false, true, "the ping failed"},
		// A TLS handshake the peer never answers is a peer that did not answer,
		// not a rejected handshake.
		{"https, never answers", "https://" + strings.TrimPrefix(listenSilently(t), "http://"), false, true, false, "something is listening but did not answer"},
		// A peer that answers with bytes that are not HTTP did answer.
		{"answers with non-HTTP bytes", listenAndSay(t, "garbage\r\n\r\n"), false, false, true, "the ping failed"},
		// Nor did one that sent part of a response and then stalled: its timeout
		// follows an answer, so it is not silence.
		{"answers partly, then stalls", listenAndSayThenHold(t, "HTTP/1.1 200 OK\r\n"), false, false, true, "the ping failed"},
		{"unrelated server, 404", notFound.URL, true, false, false, "something other than Zotero is answering"},
		// A redirect is an answer from the address asked. Followed, its refused
		// target read as "nothing accepted a connection" at this address.
		{"redirects to a closed port", redirect.URL, true, false, false, "something other than Zotero is answering"},
		{"200 without X-Zotero-Version", unsigned.URL, true, false, false, "something other than Zotero is answering"},
		// Neither reaches a socket's silence: no scheme fails before any dial,
		// and https against a plain-http server is answered, in plaintext.
		{"URL without a scheme", strings.TrimPrefix(refusedURL, "http://"), false, false, true, "the ping failed"},
		// Fails inside the transport, before any dial: a probe error with no
		// connection, which the guidance must not blame on the port's holder.
		{"unsupported scheme", "ftp://" + strings.TrimPrefix(refusedURL, "http://"), false, false, true, "the ping failed"},
		{"https to a plain-http server", "https://" + strings.TrimPrefix(notFound.URL, "http://"), false, false, true, "the ping failed"},
	} {
		if c.url == "" {
			closed := httptest.NewServer(http.NewServeMux())
			c.url = closed.URL
			closed.Close()
		}
		t.Run(c.name, func(t *testing.T) {
			h := New(c.url, WithTimeout(200*time.Millisecond)).CheckHealth(context.Background())
			if h.ZoteroRunning || h.Ready() {
				t.Fatalf("running=%v ready=%v, want both false: %+v", h.ZoteroRunning, h.Ready(), h)
			}
			// Connected drives the guidance for a probe error, so it is checked
			// wherever a probe error is expected.
			if c.probeError {
				wantConnected := c.name != "URL without a scheme" && c.name != "unsupported scheme"
				if h.Connected != wantConnected {
					t.Errorf("connected=%v, want %v", h.Connected, wantConnected)
				}
			}
			if h.Reachable != c.reachable || h.Unresponsive != c.unresponsive || (h.ProbeError != "") != c.probeError {
				t.Errorf("reachable=%v unresponsive=%v probeError=%q, want %v/%v/%v", h.Reachable, h.Unresponsive, h.ProbeError, c.reachable, c.unresponsive, c.probeError)
			}
			for _, capability := range h.Capabilities() {
				if capability.Name == CapabilityRead && capability.Reason != c.reason {
					t.Errorf("read reason = %q, want %q", capability.Reason, c.reason)
				}
			}
		})
	}
}

// X-Zotero-Version identifies Zotero whatever the status: Zotero puts it on
// every response, so a ping it answers with an error is still Zotero answering.
func TestCheckHealth_ZoteroHeaderOnErrorStatusIsZotero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Zotero-Version", "9.9.9")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	h := New(srv.URL).CheckHealth(context.Background())
	if !h.ZoteroRunning || h.ZoteroVersion != "9.9.9" {
		t.Errorf("running=%v version=%q, want true/9.9.9", h.ZoteroRunning, h.ZoteroVersion)
	}
}

// The client's own timeout is not the caller's deadline. Something accepted the
// connection and did not answer: a transport fault, not a cancellation.
func TestClientTimeout_IsTransport(t *testing.T) {
	_, _, err := New(listenSilently(t), WithTimeout(100*time.Millisecond)).Items(context.Background(), UserLibrary(), ItemsOptions{})
	if !errors.Is(err, ErrTransport) {
		t.Fatalf("err = %v, want ErrTransport", err)
	}
	if errors.Is(err, ErrZoteroDown) {
		t.Fatalf("timeout misreported as ErrZoteroDown: %v", err)
	}
}

// The rule behind the ping's verdict, on errors a stand-in socket cannot
// produce portably: a dial that times out because packets are dropped never
// connected, so it is not "something is listening"; a reset surfaces as a
// failed read on every platform, including Windows, where it is WSAECONNRESET.
func TestClassifyPing(t *testing.T) {
	dialTimeout := &url.Error{Op: "Get", URL: "http://x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: timeoutErr{}}}
	refused := &url.Error{Op: "Get", URL: "http://x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", refusedErrno())}}
	reset := &url.Error{Op: "Get", URL: "http://x", Err: &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("wsarecv", syscall.Errno(10054))}}
	dns := &url.Error{Op: "Get", URL: "http://x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "x", IsNotFound: true}}}

	for _, c := range []struct {
		name               string
		err                error
		silent, proxied    bool
		unresponsive, pErr bool
	}{
		{"refused, direct", refused, false, false, false, false},
		{"refused by a proxy", refused, false, true, false, true},
		{"dial timed out, SYNs dropped", dialTimeout, false, false, false, true},
		{"DNS failure", dns, false, false, false, true},
		{"connected, silent until the timeout", dialTimeout, true, false, true, false},
		{"silent proxy until the timeout", dialTimeout, true, true, true, false},
		// Hang-ups take several forms by timing, so none of them is unresponsive.
		{"connected, then reset", reset, true, false, false, true},
		{"connected, then EOF", io.EOF, true, false, false, true},
		{"connected, then closed as idle", errors.New("http: server closed idle connection"), true, false, false, true},
		// A peer or proxy that sent something is not silent (the caller sees the
		// first byte), so even its timeout is reported with its error.
		{"answered, then timed out", dialTimeout, false, false, false, true},
		{"proxy refused CONNECT", errors.New("Forbidden"), false, true, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			unresponsive, probeError := classifyPing(c.err, c.silent, c.proxied)
			if unresponsive != c.unresponsive || (probeError != "") != c.pErr {
				t.Errorf("unresponsive=%v probeError=%q, want %v/%v", unresponsive, probeError, c.unresponsive, c.pErr)
			}
		})
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }
