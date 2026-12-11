package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
)

// What an assistant puts into its model for each tool is its name, description and input schema,
// the three fields of a Messages API tool definition; the output schema travels in tools/list but
// not to the model. These ceilings hold the sum of those bytes over the tools a token is served, so
// a tool, a wording or an argument that makes every conversation dearer is seen in the change that
// adds it. A step that adds tools raises them in its own commit, with the old and new figure in its
// message.
const (
	readOnlyBudgetBytes = 59_000  // a Read only token, writes off
	fullBudgetBytes     = 123_500 // every capability, writes on
	toolBudgetBytes     = 3_500   // any one tool
)

// modelBytes is the compact JSON of what a model reads of tool: its name, description and input
// schema.
func modelBytes(t *testing.T, tool *mcp.Tool) int {
	t.Helper()
	b, err := json.Marshal(struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		InputSchema any    `json:"inputSchema"`
	}{tool.Name, tool.Description, tool.InputSchema})
	if err != nil {
		t.Fatal(err)
	}
	return len(b)
}

// readOnlyPreset is what the console's Read only preset grants: every view capability but members
// and the audit log.
func readOnlyPreset() []costfluent.Capability {
	return slices.DeleteFunc(costfluent.Capabilities(), func(c costfluent.Capability) bool {
		return !strings.HasPrefix(string(c), "view") || c == costfluent.CapabilityViewMembers || c == costfluent.CapabilityViewAuditLog
	})
}

// servedTools is the tools/list answer an organization token carrying capabilities gets.
func servedTools(t *testing.T, capabilities []costfluent.Capability, agentWrites bool) []*mcp.Tool {
	t.Helper()
	api, srv := newFakeAPI(t, map[string]token{tokenSecret: {capabilities: capabilities}})
	api.setAgentWrites(agentWrites)
	res, err := session(t, srv.URL, tokenSecret).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.Tools
}

func TestToolsListFitsItsBudget(t *testing.T) {
	for _, c := range []struct {
		name         string
		capabilities []costfluent.Capability
		agentWrites  bool
		budget       int
	}{
		{"read only", readOnlyPreset(), false, readOnlyBudgetBytes},
		{"full", costfluent.Capabilities(), true, fullBudgetBytes},
	} {
		t.Run(c.name, func(t *testing.T) {
			tools := servedTools(t, c.capabilities, c.agentWrites)
			type size struct {
				name  string
				bytes int
			}
			sizes := make([]size, 0, len(tools))
			total := 0
			for _, tool := range tools {
				n := modelBytes(t, tool)
				sizes = append(sizes, size{tool.Name, n})
				total += n
				if n > toolBudgetBytes {
					t.Errorf("%s is %d bytes, past the %d one tool may take", tool.Name, n, toolBudgetBytes)
				}
			}
			slices.SortFunc(sizes, func(a, b size) int { return cmp.Compare(b.bytes, a.bytes) })
			largest := make([]string, 0, 5)
			for _, s := range sizes[:min(5, len(sizes))] {
				largest = append(largest, fmt.Sprintf("%s %d", s.name, s.bytes))
			}
			whole, err := json.Marshal(map[string]any{"tools": tools})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%d tools: %d bytes, about %d tokens, as a model reads them; the whole tools/list %d bytes; largest: %s",
				len(tools), total, total/4, len(whole), strings.Join(largest, ", "))
			if total > c.budget {
				t.Errorf("%d tools take %d bytes (about %d tokens), past the budget of %d; largest: %s",
					len(tools), total, total/4, c.budget, strings.Join(largest, ", "))
			}
		})
	}
}

// sharedFields are the arguments many tools take, which shapes.go words once: an assistant reads
// each tool's copy, so a second wording of one costs bytes in every conversation and tells it the
// same argument means something else.
var sharedFields = []string{"workspace_id", "start_date", "end_date", "date_interval", "filter", "group_by", "page"}

// properties is each property of tool's input schema as its compact JSON, by name.
func properties(t *testing.T, tool *mcp.Tool) map[string]string {
	t.Helper()
	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("%s input schema %s: %v", tool.Name, raw, err)
	}
	out := map[string]string{}
	for name, p := range schema.Properties {
		out[name] = canonical(t, p)
	}
	return out
}

// canonical is raw re-encoded with its object keys sorted, so two schemas compare by content.
func canonical(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRepeatedFieldsShareOneWording(t *testing.T) {
	tools := servedTools(t, costfluent.Capabilities(), true)
	for _, field := range sharedFields {
		wordings := map[string][]string{}
		for _, tool := range tools {
			if p, ok := properties(t, tool)[field]; ok {
				wordings[p] = append(wordings[p], tool.Name)
			}
		}
		if len(wordings) > 1 {
			var lines []string
			for _, p := range slices.Sorted(maps.Keys(wordings)) {
				lines = append(lines, fmt.Sprintf("  %s: %v", p, wordings[p]))
			}
			t.Errorf("%s has %d wordings; shapes.go words it once:\n%s", field, len(wordings), strings.Join(lines, "\n"))
		}
	}
}

// repeatedLists names each get tool of tools whose output schema is a row of a list tool's, as
// "get_x repeats list_y": that list tool takes the id and reads the one object instead.
func repeatedLists(t *testing.T, tools []*mcp.Tool) []string {
	t.Helper()
	rows := map[string][]string{} // a row schema, by the list tools whose output holds it
	for _, tool := range tools {
		if !strings.HasPrefix(tool.Name, "list_") || tool.OutputSchema == nil {
			continue
		}
		raw, err := json.Marshal(tool.OutputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var schema struct {
			Properties map[string]struct {
				Items json.RawMessage `json:"items"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("%s output schema %s: %v", tool.Name, raw, err)
		}
		for _, p := range schema.Properties {
			if len(p.Items) > 0 { // an array, nullable or not
				row := canonical(t, p.Items)
				rows[row] = append(rows[row], tool.Name)
			}
		}
	}
	var repeats []string
	for _, tool := range tools {
		if !strings.HasPrefix(tool.Name, "get_") || tool.OutputSchema == nil {
			continue
		}
		raw, err := json.Marshal(tool.OutputSchema)
		if err != nil {
			t.Fatal(err)
		}
		for _, list := range rows[canonical(t, raw)] {
			repeats = append(repeats, tool.Name+" repeats "+list)
		}
	}
	return repeats
}

// A get tool whose answer is its list's row is a second tool for one read: its list takes the id.
func TestNoGetToolRepeatsItsList(t *testing.T) {
	if repeats := repeatedLists(t, servedTools(t, costfluent.Capabilities(), true)); len(repeats) > 0 {
		t.Errorf("%s: give the list tool the id and read the one object through the get endpoint", strings.Join(repeats, "; "))
	}

	// The check finds a get tool beside its list, so a pass above means there is none.
	row := map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}}
	pair := []*mcp.Tool{
		{Name: "list_things", OutputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"items": map[string]any{"type": "array", "items": row}, "next_page": map[string]any{"type": "integer"}}}},
		{Name: "get_thing", OutputSchema: row},
	}
	if got := repeatedLists(t, pair); !slices.Equal(got, []string{"get_thing repeats list_things"}) {
		t.Errorf("a get tool beside its list: %v, want it named", got)
	}
}
