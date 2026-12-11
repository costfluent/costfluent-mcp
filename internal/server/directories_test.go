package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
)

// A directory listing reads each tool's name and its three hints from the tools/list JSON itself:
// an absent destructiveHint reads as true there, so a read tool must send false, not leave it out.
func TestEveryToolCarriesTheDirectoryAnnotations(t *testing.T) {
	api, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS, capabilities: costfluent.Capabilities()}})
	api.setAgentWrites(true)
	res, err := session(t, srv.URL, tokenSecret).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != len(Catalog()) {
		t.Fatalf("%d tools listed, the catalog holds %d", len(res.Tools), len(Catalog()))
	}
	name := regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
	for _, tool := range res.Tools {
		if !name.MatchString(tool.Name) {
			t.Errorf("%q is not a directory tool name of at most 64 [a-z0-9_]", tool.Name)
		}
		raw, err := json.Marshal(tool.Annotations)
		if err != nil {
			t.Fatal(err)
		}
		var hints map[string]any
		if err := json.Unmarshal(raw, &hints); err != nil {
			t.Fatal(err)
		}
		for _, hint := range []string{"title", "readOnlyHint", "destructiveHint", "openWorldHint"} {
			if _, ok := hints[hint]; !ok {
				t.Errorf("%s's annotations leave out %s: %s", tool.Name, hint, raw)
			}
		}
		if hints["readOnlyHint"] == true && hints["destructiveHint"] != false {
			t.Errorf("%s reads only but is not annotated non-destructive: %s", tool.Name, raw)
		}
	}
}

// serverJSON finds the registry entry the server is listed by: beside the module in the toolkit and
// its public repository, and at its toolkit path from the hosted server's copy of this package.
func serverJSON(t *testing.T) string {
	t.Helper()
	for dir, _ := filepath.Abs("."); ; dir = filepath.Dir(dir) {
		for _, candidate := range []string{
			filepath.Join(dir, "server.json"),
			filepath.Join(dir, "toolkit", "costfluent-mcp", "server.json"),
		} {
			if _, err := os.Stat(candidate); err == nil {
				return candidate
			}
		}
		if dir == filepath.Dir(dir) {
			t.Fatal("no server.json above the package")
		}
	}
}

// The registry entry and initialize describe one server: a directory shows the title, description,
// website and icons initialize sends, so the two must not drift apart.
func TestInitializeNamesTheServerForDirectories(t *testing.T) {
	raw, err := os.ReadFile(serverJSON(t))
	if err != nil {
		t.Fatal(err)
	}
	var entry struct {
		Title       string     `json:"title"`
		Description string     `json:"description"`
		WebsiteURL  string     `json:"websiteUrl"`
		Icons       []mcp.Icon `json:"icons"`
	}
	if err := json.Unmarshal(raw, &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Title == "" || entry.Description == "" || entry.WebsiteURL == "" || len(entry.Icons) == 0 {
		t.Fatalf("server.json names no title, description, website or icons: %s", raw)
	}
	_, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS, capabilities: costfluent.Capabilities()}})
	info := session(t, srv.URL, tokenSecret).InitializeResult().ServerInfo
	if info.Name != "costfluent" || info.Title != entry.Title || info.Description != entry.Description ||
		info.WebsiteURL != entry.WebsiteURL || !reflect.DeepEqual(info.Icons, entry.Icons) {
		t.Errorf("initialize names %+v, server.json %+v", *info, entry)
	}
}
