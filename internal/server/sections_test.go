package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
)

// allBut is every capability but the ones named.
func allBut(drop ...costfluent.Capability) []costfluent.Capability {
	var kept []costfluent.Capability
	for _, c := range costfluent.Capabilities() {
		if !slices.Contains(drop, c) {
			kept = append(kept, c)
		}
	}
	return kept
}

func structured[T any](t *testing.T, raw any) T {
	t.Helper()
	body, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("%s: %v", body, err)
	}
	return out
}

// A composite tool reads a later section only when the token carries its capability, and names
// it in skipped otherwise, so its answer says what it left out and the audit log holds no refusal;
// the first section's refusal is the call's.
func TestCompositeToolsReadOnlyTheSectionsTheTokenMayRead(t *testing.T) {
	t.Run("a token without viewBudgets reads every section but budgets", func(t *testing.T) {
		api, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS, capabilities: allBut(costfluent.CapabilityViewBudgets)}})
		res := call(t, session(t, srv.URL, tokenSecret), "get_workspace_context", map[string]any{})
		if res.IsError {
			t.Fatalf("refused: %s", text(res))
		}
		got := structured[WorkspaceContext](t, res.StructuredContent)
		if !slices.Equal(got.Skipped, []Skipped{{Section: "budgets", Capability: costfluent.CapabilityViewBudgets}}) {
			t.Fatalf("skipped %+v, want budgets alone", got.Skipped)
		}
		if n := api.requestCount("/v1/budgets"); n != 0 {
			t.Fatalf("the budgets section was read %d times without viewBudgets", n)
		}
		if got.Budgets != nil || got.CostReports == nil || got.Dashboards == nil || got.Segments == nil || got.CostAlerts == nil ||
			got.BusinessMetrics == nil || got.TagPolicy == nil || got.Connections == nil {
			t.Fatalf("sections %+v", got)
		}
		if c := got.Connections.Items; len(c) != 1 || c[0].LastSyncStatus == nil || *c[0].LastSyncStatus != "failed" {
			t.Fatalf("connections %+v, want the one connection with its failed sync", c)
		}
		var next []string
		for _, n := range got.CallNext {
			next = append(next, n.Tool)
		}
		if !slices.Contains(next, "query_costs") || slices.Contains(next, "get_budget_grid") {
			t.Fatalf("call_next %v names a tool the context found no reason for", next)
		}
		for _, n := range next {
			if !slices.Contains(got.Token.Tools, n) {
				t.Fatalf("call_next names %s, which the token is not served (%v)", n, got.Token.Tools)
			}
		}
	})

	t.Run("another workspace refuses the whole call", func(t *testing.T) {
		api, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS, capabilities: costfluent.Capabilities()}})
		ae := refusal(t, call(t, session(t, srv.URL, tokenSecret), "get_workspace_context", map[string]any{"workspace_id": otherWS}))
		if ae.Status != http.StatusForbidden {
			t.Fatalf("refusal %+v, want 403", ae)
		}
		if n := api.requestCount("/v1/cost-reports"); n != 0 {
			t.Fatalf("a later section was read after the first was refused")
		}
	})

	t.Run("another organization's workspace is not found", func(t *testing.T) {
		_, srv := newFakeAPI(t, map[string]token{"cfk_org": {capabilities: costfluent.Capabilities()}})
		ae := refusal(t, call(t, session(t, srv.URL, "cfk_org"), "get_workspace_context", map[string]any{"workspace_id": foreignWS}))
		if ae.Status != http.StatusNotFound {
			t.Fatalf("refusal %+v, want 404", ae)
		}
	})

	// The fake API ignores search, as a server older than the tool does, so the metric's unit still
	// matches here; a server that searches matches a metric by its name alone.
	t.Run("a search finds a word in an alert's name, an annotation's text and a metric's unit", func(t *testing.T) {
		api, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS, capabilities: costfluent.Capabilities()}})
		api.override = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/v1/annotations" {
				return false
			}
			reply(w, map[string]any{"links": onePage(r), "data": []map[string]any{
				{"id": "ann_egress", "date": "2026-10-20", "source": "manual", "text": "Egress doubled after the CDN move",
					"costReportIds": []string{}, "createdAt": "2026-10-21T08:00:00Z"}}})
			return true
		}
		res := call(t, session(t, srv.URL, tokenSecret), "search_saved_objects", map[string]any{"query": "EGRESS"})
		if res.IsError {
			t.Fatalf("refused: %s", text(res))
		}
		got := structured[SearchResult](t, res.StructuredContent)
		var kinds []string
		for _, m := range got.Matches {
			kinds = append(kinds, m.Kind+":"+m.ID)
		}
		if !slices.Equal(kinds, []string{"cost_alert:cal_1", "annotation:ann_egress", "business_metric:bm_1"}) {
			t.Fatalf("matches %v, want the alert, the annotation and the metric", kinds)
		}
		if q := api.lastQuery("/v1/annotations"); q.Get("text") != "egress" || q.Get("includeResolved") != "true" {
			t.Fatalf("the annotations section asked %v, want the words and resolved ones too", q)
		}
		if len(got.Skipped) != 0 {
			t.Fatalf("skipped %+v for a token with every capability", got.Skipped)
		}
	})

	t.Run("a token without viewCostReportSubscriptions searches every other kind", func(t *testing.T) {
		api, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS,
			capabilities: allBut(costfluent.CapabilityViewCostReportSubscriptions)}})
		res := call(t, session(t, srv.URL, tokenSecret), "search_saved_objects", map[string]any{"query": "in ws_own"})
		got := structured[SearchResult](t, res.StructuredContent)
		if !slices.Equal(got.Skipped, []Skipped{{Section: "report_subscriptions", Capability: costfluent.CapabilityViewCostReportSubscriptions}}) {
			t.Fatalf("skipped %+v, want report_subscriptions alone", got.Skipped)
		}
		if n := api.requestCount("/v1/cost-report-subscriptions"); n != 0 {
			t.Fatalf("subscriptions were read %d times without viewCostReportSubscriptions", n)
		}
		seen := map[string]bool{}
		for _, m := range got.Matches {
			seen[m.Kind] = true
		}
		for _, kind := range []string{"cost_report", "saved_filter", "folder", "dashboard", "budget", "segment", "virtual_tag", "cost_alert", "annotation", "business_metric"} {
			if !seen[kind] {
				t.Errorf("no %s matched %q: %+v", kind, "in ws_own", got.Matches)
			}
		}
	})

	t.Run("every paged kind hands the words to the API's search", func(t *testing.T) {
		api, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS, capabilities: costfluent.Capabilities()}})
		if res := call(t, session(t, srv.URL, tokenSecret), "search_saved_objects", map[string]any{"query": "Egress  PROD"}); res.IsError {
			t.Fatalf("refused: %s", text(res))
		}
		for _, path := range []string{"/v1/cost-reports", "/v1/saved-filters", "/v1/dashboards", "/v1/budgets", "/v1/segments",
			"/v1/virtual-tags", "/v1/cost-alerts", "/v1/business-metrics", "/v1/cost-report-subscriptions"} {
			if q := api.lastQuery(path); q.Get("search") != "egress prod" {
				t.Errorf("%s asked %v, want search=egress prod", path, q)
			}
		}
		for _, path := range []string{"/v1/folders", "/v1/annotations"} {
			if q := api.lastQuery(path); q.Has("search") {
				t.Errorf("%s asked %v, a kind that reads its own way", path, q)
			}
		}
	})

	t.Run("words longer than the API's search still answer, matched by the tool alone", func(t *testing.T) {
		paged := []string{"/v1/cost-reports", "/v1/saved-filters", "/v1/dashboards", "/v1/budgets", "/v1/segments",
			"/v1/virtual-tags", "/v1/cost-alerts", "/v1/business-metrics", "/v1/cost-report-subscriptions"}
		for _, tc := range []struct {
			name, query string
			sent        bool
		}{
			{"200 characters, the most the API takes", "egress " + strings.Repeat("x", 193), true},
			{"201 characters", "egress " + strings.Repeat("x", 194), false},
			// 199 code units but 300 bytes: the API counts UTF-16 code units, not bytes.
			{"non-ASCII words within the limit", strings.Repeat("ü", 100) + " " + strings.Repeat("é", 98), true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				api, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS, capabilities: costfluent.Capabilities()}})
				if res := call(t, session(t, srv.URL, tokenSecret), "search_saved_objects", map[string]any{"query": tc.query}); res.IsError {
					t.Fatalf("refused: %s", text(res))
				}
				for _, path := range paged {
					if q := api.lastQuery(path); q.Has("search") != tc.sent {
						t.Errorf("%s asked %v, want search sent %v", path, q, tc.sent)
					}
				}
				if q := api.lastQuery("/v1/annotations"); q.Has("text") != tc.sent {
					t.Errorf("/v1/annotations asked %v, want text sent %v", q, tc.sent)
				}
			})
		}
	})

	t.Run("a report past the 500th is found when the API searches", func(t *testing.T) {
		api, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS, capabilities: costfluent.Capabilities()}})
		api.override = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/v1/cost-reports" {
				return false
			}
			// A workspace of 600 reports whose one match is the 501st: the API's search answers it alone,
			// and a read without the search walks six pages of 100.
			if r.URL.Query().Get("search") != "" {
				reply(w, map[string]any{"links": onePage(r), "data": []map[string]any{{"id": "rpt_501", "title": "Egress prod 501"}}})
				return true
			}
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			var rows []map[string]any
			for i := 1; i <= 100; i++ {
				n := (page-1)*100 + i
				title := "Report " + strconv.Itoa(n)
				if n == 501 {
					title = "Egress prod 501"
				}
				rows = append(rows, map[string]any{"id": "rpt_" + strconv.Itoa(n), "title": title})
			}
			links := map[string]any{"self": r.URL.Path}
			if page < 6 {
				links["next"] = r.URL.Path + "?page=" + strconv.Itoa(page+1)
			}
			reply(w, map[string]any{"links": links, "data": rows})
			return true
		}
		res := call(t, session(t, srv.URL, tokenSecret), "search_saved_objects", map[string]any{"query": "egress prod"})
		if res.IsError {
			t.Fatalf("refused: %s", text(res))
		}
		got := structured[SearchResult](t, res.StructuredContent)
		if !slices.ContainsFunc(got.Matches, func(m Match) bool { return m.Kind == "cost_report" && m.ID == "rpt_501" }) {
			t.Fatalf("matches %+v, want the 501st report", got.Matches)
		}
	})

	t.Run("a search with no word is refused before any read", func(t *testing.T) {
		api, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS, capabilities: costfluent.Capabilities()}})
		res := call(t, session(t, srv.URL, tokenSecret), "search_saved_objects", map[string]any{"query": "  "})
		if !res.IsError || !strings.Contains(text(res), "query must name at least one word") {
			t.Fatalf("result %s, want the refusal of an empty query", text(res))
		}
		if n := api.requestCount("/v1/cost-reports"); n != 0 {
			t.Fatalf("an empty search read the API")
		}
	})
}

// A composite tool whose read of any one section the API refuses fails with that refusal, so an
// assistant never takes an answer missing a section it was allowed for as the whole workspace. The
// reads are the ones a call that succeeds makes, so a section added later is refused here too.
func TestCompositeToolsFailWithTheRefusalOfAnySectionTheyRead(t *testing.T) {
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"get_workspace_context", map[string]any{}},
		{"search_saved_objects", map[string]any{"query": "in ws_own"}},
	} {
		tokens := map[string]token{"cfk_org": {capabilities: costfluent.Capabilities()}}
		args := map[string]any{"workspace_id": ownWS}
		for k, v := range c.args {
			args[k] = v
		}
		api, srv := newFakeAPI(t, tokens)
		if res := call(t, session(t, srv.URL, "cfk_org"), c.tool, args); res.IsError {
			t.Fatalf("%s refused: %s", c.tool, text(res))
		}
		var reads []string
		api.mu.Lock()
		for _, e := range api.exchanges {
			if e.method == http.MethodGet && e.path != "/v1/me" && !slices.Contains(reads, e.path) {
				reads = append(reads, e.path)
			}
		}
		api.mu.Unlock()
		if len(reads) < 2 {
			t.Fatalf("%s read %v, want every section it reads", c.tool, reads)
		}
		for _, path := range reads {
			t.Run(c.tool+" "+path, func(t *testing.T) {
				api, srv := newFakeAPI(t, tokens)
				api.override = func(w http.ResponseWriter, r *http.Request) bool {
					if r.URL.Path != path {
						return false
					}
					problem(w, http.StatusForbidden, "forbidden", "Forbidden", "The token may not read "+path)
					return true
				}
				ae := refusal(t, call(t, session(t, srv.URL, "cfk_org"), c.tool, args))
				if ae.Status != http.StatusForbidden || ae.Detail != "The token may not read "+path {
					t.Fatalf("refusal %+v, want the API's refusal of %s", ae, path)
				}
			})
		}
	}
}

// get_workspace_context says when every connection it read is the sample connection, and says
// nothing when a real connection sits beside it.
func TestGetWorkspaceContextSaysWhenTheWorkspaceHoldsSampleDataOnly(t *testing.T) {
	for _, c := range []struct {
		name      string
		providers []map[string]any
		want      string
	}{
		{"sample only", []map[string]any{{"id": "prv_aws", "key": "aws", "displayName": "Sample", "status": "active", "isSample": true}}, sampleDataOnly},
		{"sample beside a real connection", []map[string]any{
			{"id": "prv_aws", "key": "aws", "displayName": "Sample", "status": "active", "isSample": true},
			{"id": "prv_gcp", "key": "gcp", "displayName": "Production", "status": "active", "isSample": false}}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			api, srv := newFakeAPI(t, map[string]token{tokenSecret: {workspace: ownWS, capabilities: costfluent.Capabilities()}})
			api.override = func(w http.ResponseWriter, r *http.Request) bool {
				switch r.URL.Path {
				case "/v1/providers":
					reply(w, map[string]any{"links": onePage(r), "data": c.providers})
				case "/v1/workspace-providers":
					var links []map[string]any
					for _, p := range c.providers {
						links = append(links, map[string]any{"id": "wsp_" + p["id"].(string), "workspaceId": ownWS,
							"providerId": p["id"], "providerName": p["displayName"]})
					}
					reply(w, map[string]any{"links": onePage(r), "data": links})
				default:
					return false
				}
				return true
			}
			got := structured[WorkspaceContext](t, call(t, session(t, srv.URL, tokenSecret), "get_workspace_context", map[string]any{}).StructuredContent)
			if got.SampleData != c.want {
				t.Fatalf("sample_data %q, want %q", got.SampleData, c.want)
			}
		})
	}
}

// call_next suggests a tool only to a token it is served to and the API answers: collection status
// is an organization token's read, so a workspace token is never sent to it.
func TestCallNextSuggestsOnlyWhatTheTokenCanCall(t *testing.T) {
	failed := "failed"
	failedSync := WorkspaceContext{Connections: &Section[Connection]{Items: []Connection{{ID: "prv_aws", LastSyncStatus: &failed}}}}
	servedTo := func(tokenType string) []string {
		return ToolNames(&costfluent.Me{TokenType: tokenType,
			Capabilities: []costfluent.Capability{costfluent.CapabilityViewProviders, costfluent.CapabilityViewCosts}})
	}
	tools := func(next []NextCall) []string {
		var out []string
		for _, n := range next {
			out = append(out, n.Tool)
		}
		return out
	}
	for _, c := range []struct {
		name   string
		served []string
		want   []string
	}{
		{"an organization token with a failed sync", servedTo(costfluent.TokenTypeOrganization), []string{"get_collection_status", "query_costs"}},
		{"a workspace token with a failed sync", servedTo(costfluent.TokenTypeWorkspace), []string{"query_costs"}},
		{"a tool the token is not served", []string{"query_costs"}, []string{"query_costs"}},
		{"no tool served", nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := tools(callNext(failedSync, c.served)); !slices.Equal(got, c.want) {
				t.Fatalf("call_next %v, want %v", got, c.want)
			}
		})
	}
}
