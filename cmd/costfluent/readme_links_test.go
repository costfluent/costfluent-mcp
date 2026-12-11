package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The one-click install links in the README, in the forms the vendors' docs gave on 2026-12-09:
// Cursor's cursor://anysphere.cursor-deeplink/mcp/install?name=<name>&config=<config>, config being
// the base64 of the server's mcp.json entry without its name (docs.grok.com/build/agents-window/mcp/install-links,
// where cursor.com's page now redirects, the editor being sold as Grok Build since 2026-11-30), and
// VS Code's vscode:mcp/install?<URL-encoded JSON of the entry with its name>
// (code.visualstudio.com/api/extension-guides/ai/mcp), an HTTP entry being {"type":"http","url":...}
// (code.visualstudio.com/docs/agents/reference/mcp-configuration). Neither form carries a prompt for
// a token, so a link to the hosted server holds only its URL and the reader signs in, and VS Code
// gets no link to the local server, whose entry needs the token. A link cannot know where the
// reader's binary lives, so the local Cursor link holds the entry with the bare mcpBinary, the one
// mcp install writes when it finds the server neither beside itself nor on PATH. The hosted links
// come first, the local one after them.
var (
	cursorInstallLink = regexp.MustCompile(`cursor://anysphere\.cursor-deeplink/mcp/install\?[^)\s]+`)
	vscodeInstallLink = regexp.MustCompile(`vscode(?:-insiders)?:mcp/install\?[^)\s]+`)
)

// hostedServerURL is the hosted server, which mcp install never writes: the README's hosted links
// are the only place this module names it.
const hostedServerURL = "https://mcp.costfluent.com"

// The README is the public one, at the module's root in this repository and in the published mirror.
const readmePath = "../../README.md"

func TestTheReadmeOneClickLinksAreTheHostedAndInstallEntries(t *testing.T) {
	readme, err := os.ReadFile(readmePath)
	if err != nil {
		t.Fatal(err)
	}
	links := cursorInstallLink.FindAllString(string(readme), -1)
	if len(links) != 2 {
		t.Fatalf("README holds %d Cursor install links, want the hosted one and the local one: %q", len(links), links)
	}
	hosted, err := json.Marshal(map[string]string{"url": hostedServerURL})
	if err != nil {
		t.Fatal(err)
	}
	local, err := json.Marshal(mcpClients[clientCursor].entry(mcpBinary))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]byte{hosted, local} {
		name, config := cursorLinkParts(t, links[i])
		if name != serverName {
			t.Errorf("Cursor link %d names the server %q, want %q", i+1, name, serverName)
		}
		if !bytes.Equal(config, want) {
			t.Errorf("Cursor link %d's config is\n%s\nwant\n%s", i+1, config, want)
		}
	}
	vscode := vscodeInstallLink.FindAllString(string(readme), -1)
	if len(vscode) != 1 {
		t.Fatalf("README holds %d VS Code install links, want the hosted one alone: %q", len(vscode), vscode)
	}
	entry, err := vscodeLinkEntry(vscode[0])
	if err != nil {
		t.Fatalf("VS Code link: %v", err)
	}
	if want := (vscodeEntry{Name: serverName, Type: "http", URL: hostedServerURL}); entry != want {
		t.Errorf("VS Code link's entry is %+v, want %+v", entry, want)
	}
}

// vscodeEntry is a VS Code link's entry for an HTTP server, with its name.
type vscodeEntry struct {
	Name string `json:"name"`
	Type string `json:"type"`
	URL  string `json:"url"`
}

// vscodeLinkEntry reads the entry off a VS Code link, refusing a key an HTTP entry with its name
// does not have, such as a command or a token header.
func vscodeLinkEntry(link string) (vscodeEntry, error) {
	_, query, _ := strings.Cut(link, "?")
	raw, err := url.QueryUnescape(query)
	if err != nil {
		return vscodeEntry{}, fmt.Errorf("entry %q is not URL-encoded: %w", query, err)
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var entry vscodeEntry
	if err := decoder.Decode(&entry); err != nil {
		return vscodeEntry{}, fmt.Errorf("entry %s is not a named HTTP entry: %w", raw, err)
	}
	return entry, nil
}

// cursorLinkParts reads name and config off a Cursor link as written, without query unescaping,
// because standard base64 may hold a + that unescaping would turn into a space.
func cursorLinkParts(t *testing.T, link string) (string, []byte) {
	t.Helper()
	_, query, _ := strings.Cut(link, "?")
	params := map[string]string{}
	for pair := range strings.SplitSeq(query, "&") {
		key, value, _ := strings.Cut(pair, "=")
		params[key] = value
	}
	config, err := base64.StdEncoding.DecodeString(params["config"])
	if err != nil {
		t.Fatalf("Cursor link's config %q is not standard base64: %v", params["config"], err)
	}
	return params["name"], config
}

func TestACursorLinkWithAnotherEntryIsTold(t *testing.T) {
	other := base64.StdEncoding.EncodeToString([]byte(`{"command":"costfluent-mcp","args":[],"env":{"COSTFLUENT_API_TOKEN":"<token>"}}`))
	name, config := cursorLinkParts(t, "cursor://anysphere.cursor-deeplink/mcp/install?name=costfluent&config="+other)
	want, _ := json.Marshal(mcpClients[clientCursor].entry(mcpBinary))
	if name != serverName || bytes.Equal(config, want) {
		t.Errorf("a link embedding the token reads as the install entry: %s", config)
	}
}

func TestAVSCodeLinkWithACommandOrAHeaderIsTold(t *testing.T) {
	for _, entry := range []string{
		`{"name":"costfluent","type":"stdio","command":"costfluent-mcp"}`,
		`{"name":"costfluent","type":"http","url":"https://mcp.costfluent.com","headers":{"Authorization":"Bearer x"}}`,
	} {
		if _, err := vscodeLinkEntry("vscode:mcp/install?" + url.QueryEscape(entry)); err == nil {
			t.Errorf("the entry %s reads as a named HTTP entry", entry)
		}
	}
}
