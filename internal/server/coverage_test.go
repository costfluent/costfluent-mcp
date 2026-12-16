package server

import (
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
)

// readsWithoutATool are the Public API's reads no tool calls, each with why. A read the contract
// gains fails TestEveryPublicReadHasAToolOrAReason until a tool calls it or it is listed here.
var readsWithoutATool = map[string]string{
	"/v1/ping": "a health check",

	"/v1/exchange-rates":                                 "amounts arrive converted, with their conversion named",
	"/v1/exchange-rates/currencies":                      "amounts arrive converted, with their conversion named",
	"/v1/exchange-rates/rate":                            "amounts arrive converted, with their conversion named",
	"/v1/workspaces/{workspaceId}/exchange-rates/policy": "amounts arrive converted, with their conversion named",

	"/v1/savings-views":                 "a console layout, not data",
	"/v1/savings-views/{savingsViewId}": "a console layout, not data",

	"/v1/providers/{providerId}/sync-history":   "a setup and support question the docs tools answer",
	"/v1/providers/available":                   "a setup and support question the docs tools answer",
	"/v1/providers/aws/connector":               "a setup and support question the docs tools answer",
	"/v1/contracting/data-processing-agreement": "a setup and support question the docs tools answer",

	"/v1/custom-providers/{providerId}/uploads":            "the uploading pipeline's own record",
	"/v1/custom-providers/{providerId}/uploads/{uploadId}": "the uploading pipeline's own record",

	"/v1/workspace-providers/{workspaceProviderId}": "its list carries the whole object",
	"/v1/tag-keys/{tagKeyId}":                       "its list carries the whole object",
	"/v1/saved-filters/{filterId}":                  "its list carries the whole object",
	"/v1/folders/{folderId}":                        "its list carries the whole object",
	"/v1/budgets/{budgetId}":                        "its list carries the whole object",
	"/v1/business-metrics/{metricId}":               "its list carries the whole object",
	"/v1/providers/{providerId}":                    "its list carries the whole object",
	"/v1/events/{eventId}":                          "its list carries the whole object",

	"/v1/dashboards/{dashboardId}/versions": "a dashboard's history, which the console restores",

	"/v1/apps/{appId}": "its list carries the object, without its config",

	"/v1/users":                              "members are not an assistant's to read",
	"/v1/users/{userId}":                     "members are not an assistant's to read",
	"/v1/teams/{teamId}":                     "members are not an assistant's to read",
	"/v1/teams/{teamId}/workspaces":          "members are not an assistant's to read",
	"/v1/dashboards/{dashboardId}/access":    "an access list names members, which are not an assistant's to read",
	"/v1/cost-reports/{costReportId}/access": "an access list names members, which are not an assistant's to read",
	"/v1/cost-alerts/{alertId}/access":       "an access list names members, which are not an assistant's to read",
	"/v1/audit-logs":                         "the audit log is not an assistant's to read",
}

// startupReads are what a session reads before any tool call, which no tool reaches on its own.
var startupReads = []string{"/v1/me"}

// variantCalls are tool calls whose arguments reach a read their toolCases call does not: a list's
// one object by ID, a report's one recorded month.
var variantCalls = []struct {
	name string
	args map[string]any
}{
	{"list_savings_items", map[string]any{"savings_item_id": "sav_1"}},
	{"get_cost_report_snapshots", map[string]any{"cost_report_id": reportID, "month": "2026-11"}},
	{"list_virtual_tags", map[string]any{"virtual_tag_id": "vt_1"}},
	{"list_allocation_lookups", map[string]any{"lookup_id": "alk_1"}},
	{"get_collection_status", map[string]any{"connection_id": "prv_aws"}},
	{"list_cost_estimates", map[string]any{"cost_estimate_id": "cest_1"}},
	{"list_cost_report_subscription_runs", map[string]any{"subscription_id": "sub_1", "run_id": "run_1"}},
}

// TestEveryPublicReadHasAToolOrAReason calls every tool against the fake API with a token holding
// every capability, and holds each GET of the contract to being reached by a tool or listed in
// readsWithoutATool; a listed read a tool now reaches fails too, so the list stays true.
func TestEveryPublicReadHasAToolOrAReason(t *testing.T) {
	raw, err := os.ReadFile("../costfluent/testdata/public.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	type read struct {
		template string
		pattern  *regexp.Regexp
	}
	var reads []read
	for path, methods := range doc.Paths {
		if _, ok := methods["get"]; !ok {
			continue
		}
		pattern := "^" + regexp.MustCompile(`\\\{[^}]+\\\}`).ReplaceAllString(regexp.QuoteMeta(path), `[^/]+`) + "$"
		reads = append(reads, read{path, regexp.MustCompile(pattern)})
	}
	// A literal path outranks a template it also matches: /v1/costs/change is not /v1/costs/{x}.
	sort.Slice(reads, func(i, j int) bool {
		return strings.Count(reads[i].template, "{") < strings.Count(reads[j].template, "{")
	})

	api, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS, capabilities: costfluent.Capabilities()}})
	api.setAgentWrites(true)
	cs := session(t, srv.URL, tokenSecret)
	for _, tc := range toolCases {
		call(t, cs, tc.name, tc.args)
	}
	for _, wc := range writeCases {
		call(t, cs, wc.name, wc.args)
	}
	for _, vc := range variantCalls {
		call(t, cs, vc.name, vc.args)
	}

	reached := map[string]bool{}
	api.mu.Lock()
	for _, e := range api.exchanges {
		if e.method != http.MethodGet {
			continue
		}
		for _, r := range reads {
			if r.pattern.MatchString(e.path) {
				reached[r.template] = true
				break
			}
		}
	}
	api.mu.Unlock()

	var missing, stale []string
	for _, r := range reads {
		if slices.Contains(startupReads, r.template) {
			continue
		}
		_, excused := readsWithoutATool[r.template]
		switch {
		case !reached[r.template] && !excused:
			missing = append(missing, r.template)
		case reached[r.template] && excused:
			stale = append(stale, r.template)
		}
	}
	for template := range readsWithoutATool {
		if !slices.ContainsFunc(reads, func(r read) bool { return r.template == template }) {
			stale = append(stale, template+" (no longer in the contract)")
		}
	}
	slices.Sort(missing)
	slices.Sort(stale)
	if len(missing) > 0 {
		t.Errorf("GETs no tool reaches and readsWithoutATool does not list:\n%s", strings.Join(missing, "\n"))
	}
	if len(stale) > 0 {
		t.Errorf("readsWithoutATool lists GETs a tool reaches or the contract dropped:\n%s", strings.Join(stale, "\n"))
	}
}
