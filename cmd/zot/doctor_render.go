package main

import (
	"fmt"
	"io"

	"github.com/heibench/zotgo/internal/zotero"
)

// renderHealth writes a human-readable doctor report: what was probed, what the
// endpoint can do, and — for the states that block zotgo — how to fix it. The
// status lines and guidance are endpoint-specific; the capability list is not.
func renderHealth(w io.Writer, h zotero.Health, libraries []zotero.LibraryFiles) {
	fmt.Fprintf(w, "zot doctor — checking the %s endpoint at %s\n\n", h.Endpoint.Kind, h.Endpoint.BaseURL)

	web := h.Endpoint.Kind == zotero.EndpointWeb
	if web {
		renderWebStatus(w, h)
	} else {
		renderLocalStatus(w, h)
	}

	renderCapabilities(w, h.Capabilities())
	renderLibraries(w, libraries)

	// Guidance ends the report, so the summary line ("Ready.") is genuinely last.
	if web {
		renderWebGuidance(w, h)
	} else {
		renderLocalGuidance(w, h)
	}
}

func renderLocalStatus(w io.Writer, h zotero.Health) {
	switch {
	case h.ZoteroRunning:
	case h.Reachable:
		fmt.Fprintf(w, "  %s Something other than Zotero is answering at %s\n", cross, h.Endpoint.BaseURL)
		return
	case h.Unresponsive && h.Proxy != "":
		fmt.Fprintf(w, "  %s The proxy %s accepted the connection, and no answer came through it\n", cross, h.Proxy)
		return
	case h.Unresponsive:
		fmt.Fprintf(w, "  %s Something is listening at %s but did not answer\n", cross, h.Endpoint.BaseURL)
		return
	case h.ProbeError != "":
		fmt.Fprintf(w, "  %s The ping failed: %s\n", cross, h.ProbeError)
		return
	default:
		fmt.Fprintf(w, "  %s Nothing accepted a connection at %s\n", cross, h.Endpoint.BaseURL)
		return
	}
	fmt.Fprintf(w, "  %s Zotero running%s\n", check, versionSuffix(h.ZoteroVersion))
	if h.LocalAPIEnabled {
		fmt.Fprintf(w, "  %s Local API enabled%s\n", check, schemaSuffix(h.SchemaVersion, h.APIVersion))
	} else {
		fmt.Fprintf(w, "  %s Local API disabled\n", cross)
	}
}

func renderLocalGuidance(w io.Writer, h zotero.Health) {
	if h.Proxy != "" && !h.ZoteroRunning {
		fmt.Fprintf(w, "\nThe ping went through the proxy %s (HTTP_PROXY / HTTPS_PROXY), so the\n", h.Proxy)
		fmt.Fprint(w, "result above describes the proxy, not Zotero. If Zotero is reachable directly,\n")
		fmt.Fprint(w, "add its host to NO_PROXY.\n")
	}
	switch {
	case h.Reachable && !h.ZoteroRunning:
		fmt.Fprint(w, "\nA server answered there, but not as Zotero: Zotero marks every response with\n")
		fmt.Fprint(w, "X-Zotero-Version, and this one had none. Another program has the port, a proxy\n")
		fmt.Fprint(w, "answered for it, or --url / ZOTGO_BASE_URL points somewhere else.\n")
	case h.ProbeError != "" && h.Proxy != "":
		fmt.Fprint(w, "\nThe ping failed at or through the proxy, so this says nothing about whether\n")
		fmt.Fprint(w, "Zotero is running. Check that the proxy is reachable and allows the address,\n")
		fmt.Fprint(w, "or bypass it with NO_PROXY.\n")
	case h.ProbeError != "" && h.Connected:
		fmt.Fprint(w, "\nSomething accepted the connection, but the exchange failed before a usable\n")
		fmt.Fprint(w, "HTTP answer, so it says nothing about whether Zotero is running. Another\n")
		fmt.Fprint(w, "program may hold the port, or the scheme in --url / ZOTGO_BASE_URL may be\n")
		fmt.Fprint(w, "wrong (Zotero listens on http://localhost:23119 by default).\n")
	case h.ProbeError != "":
		fmt.Fprint(w, "\nNo connection was made, so this says nothing about whether Zotero is running.\n")
		fmt.Fprint(w, "Check the scheme and host in --url / ZOTGO_BASE_URL (Zotero listens on\n")
		fmt.Fprint(w, "http://localhost:23119 by default), that the host resolves, and that no\n")
		fmt.Fprint(w, "firewall drops the connection.\n")
	case h.Unresponsive && h.Proxy != "":
		fmt.Fprint(w, "\nThe proxy, or whatever it relays to, did not answer before the timeout.\n")
	case h.Unresponsive:
		fmt.Fprint(w, "\nSomething accepted the connection but sent no answer. Zotero may still be\n")
		fmt.Fprint(w, "starting or busy; re-run `zot doctor`. If it persists, another program may hold\n")
		fmt.Fprint(w, "the port.\n")
	case !h.ZoteroRunning:
		fmt.Fprint(w, "\nIn order of likelihood:\n")
		fmt.Fprint(w, "  1. Zotero 7+ is not running. Start the desktop app, then re-run `zot doctor`.\n")
		fmt.Fprint(w, "  2. Zotero serves a different port (extensions.zotero.httpServer.port,\n")
		fmt.Fprint(w, "     23119 by default). Point --url or ZOTGO_BASE_URL at it.\n")
		fmt.Fprint(w, "  3. zot runs where localhost is not Zotero's machine: a container, WSL2, or\n")
		fmt.Fprint(w, "     another network namespace. Point --url at an address where Zotero accepts\n")
		fmt.Fprint(w, "     connections, and list that host in NO_PROXY if HTTP_PROXY is set.\n")
		fmt.Fprint(w, "zotgo talks to a running Zotero over HTTP; it never reads your database directly.\n")
	case !h.LocalAPIEnabled:
		fmt.Fprint(w, "\nzotgo reads your library through Zotero's Local API, which is off by default.\n")
		fmt.Fprint(w, "To enable it:\n")
		fmt.Fprint(w, "  1. Zotero → Settings → Advanced → General\n")
		fmt.Fprint(w, "  2. Check \"Allow other applications on this computer to communicate with Zotero\"\n")
		fmt.Fprint(w, "  3. Re-run `zot doctor`\n")
	default:
		fmt.Fprint(w, "\nReady. zotgo can read your library.\n")
	}
}

func renderWebStatus(w io.Writer, h zotero.Health) {
	if !h.Reachable {
		fmt.Fprintf(w, "  %s api.zotero.org unreachable\n", cross)
		return
	}
	fmt.Fprintf(w, "  %s Web API reachable%s\n", check, schemaSuffix(h.SchemaVersion, h.APIVersion))
	if h.KeyValid {
		fmt.Fprintf(w, "  %s API key accepted (user %d)\n", check, h.WebUserID)
	} else {
		fmt.Fprintf(w, "  %s API key rejected\n", cross)
	}
}

func renderWebGuidance(w io.Writer, h zotero.Health) {
	switch {
	case !h.Reachable:
		fmt.Fprint(w, "\nCould not reach api.zotero.org. Check your network connection, then re-run.\n")
	case !h.KeyValid:
		fmt.Fprint(w, "\nzotgo authenticates to the Web API with a personal API key in ZOTGO_API_KEY.\n")
		fmt.Fprint(w, "Create one at https://www.zotero.org/settings/keys, then:\n")
		fmt.Fprint(w, "  export ZOTGO_API_KEY=…\n")
		fmt.Fprint(w, "  zot doctor --web\n")
	default:
		fmt.Fprint(w, "\nReady. zotgo can read your library over the Web API.\n")
	}
}

// renderCapabilities lists what the endpoint offers. Unsupported entries carry
// their reason, so an absent capability is never a bare cross.
//
// Reasons are aligned by explicit padding rather than a tabwriter: a supported
// line has no reason cell, and a tabwriter would leave it out of the column
// width and misalign the rest — or pad it with trailing whitespace.
func renderCapabilities(w io.Writer, caps []zotero.CapabilityStatus) {
	width := 0
	for _, c := range caps {
		if !c.Supported && len(c.Name) > width {
			width = len(c.Name)
		}
	}

	fmt.Fprint(w, "\nCapabilities:\n")
	for _, c := range caps {
		if c.Supported {
			fmt.Fprintf(w, "  %s %s\n", check, c.Name)
			continue
		}
		fmt.Fprintf(w, "  %s %-*s  %s\n", cross, width, c.Name, c.Reason)
	}
}

// renderLibraries lists, per library the running Zotero can file into, whether
// it accepts attachment files. It is silent when there is nothing to report
// (the probe failed, or the endpoint is the Web API), so a clean run is not
// cluttered. The endpoint-level local-file-access capability can be ✓ while a
// specific group here is ✗ — that gap is the whole point of the section.
func renderLibraries(w io.Writer, libraries []zotero.LibraryFiles) {
	if len(libraries) == 0 {
		return
	}
	width := 0
	for _, l := range libraries {
		if len(l.Name) > width {
			width = len(l.Name)
		}
	}
	fmt.Fprint(w, "\nLibraries:\n")
	for _, l := range libraries {
		if l.FilesEditable {
			fmt.Fprintf(w, "  %-*s  files %s\n", width, l.Name, check)
			continue
		}
		fmt.Fprintf(w, "  %-*s  files %s  attachments not accepted\n", width, l.Name, cross)
	}
}

const (
	check = "✓"
	cross = "✗"
)

func versionSuffix(v string) string {
	if v == "" {
		return ""
	}
	return fmt.Sprintf("  (v%s)", v)
}

func schemaSuffix(schemaVer, apiVer string) string {
	switch {
	case schemaVer != "" && apiVer != "":
		return fmt.Sprintf("  (schema %s, API v%s)", schemaVer, apiVer)
	case apiVer != "":
		return fmt.Sprintf("  (API v%s)", apiVer)
	default:
		return ""
	}
}
