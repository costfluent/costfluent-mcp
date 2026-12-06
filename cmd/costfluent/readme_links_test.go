package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The one-click install links in the README, in the forms the vendors' docs gave on 2026-11-27:
// Cursor's cursor://anysphere.cursor-deeplink/mcp/install?name=<name>&config=<config>, config being
// the base64 of the server's mcp.json entry without its name (cursor.com/docs/context/mcp/install-links),
// and VS Code's vscode:mcp/install?<URL-encoded JSON of the entry with its name>
// (code.visualstudio.com/api/extension-guides/ai/mcp), whose docs say nothing of inputs. VS Code's
// entry reads the token from its inputs prompt, so a link without that prompt would start the server
// with no token: the README carries no VS Code link, and VS Code keeps mcp install. A link cannot
// know where the reader's binary lives, so the Cursor link holds the entry with the bare mcpBinary,
// the one mcp install writes when it finds the server neither beside itself nor on PATH.
var (
	cursorInstallLink = regexp.MustCompile(`cursor://anysphere\.cursor-deeplink/mcp/install\?[^)\s]+`)
	vscodeInstallLink = regexp.MustCompile(`vscode(?:-insiders)?:mcp/install\?`)
)

// The README is the public one, at the module's root in this repository and in the published mirror.
const readmePath = "../../README.md"

func TestTheReadmeOneClickLinksAreTheInstallEntry(t *testing.T) {
	readme, err := os.ReadFile(readmePath)
	if err != nil {
		t.Fatal(err)
	}
	links := cursorInstallLink.FindAllString(string(readme), -1)
	if len(links) != 1 {
		t.Fatalf("README holds %d Cursor install links, want 1: %q", len(links), links)
	}
	name, config := cursorLinkParts(t, links[0])
	if name != serverName {
		t.Errorf("Cursor link names the server %q, want %q", name, serverName)
	}
	want, err := json.Marshal(mcpClients[clientCursor].entry(mcpBinary))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(config, want) {
		t.Errorf("Cursor link's config is\n%s\nwant mcp install's cursor entry\n%s", config, want)
	}
	if vscodeInstallLink.Match(readme) {
		t.Error("README holds a VS Code install link, whose documented form carries no inputs prompt for the token")
	}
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
