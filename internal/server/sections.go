package server

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
)

// A composite tool answers from several list reads, its sections, each behind its own endpoint's
// capability. The tool's capability is its first section's, so the gate, the CLI and the docs keep
// one capability per tool, and the first section's refusal (another workspace's 403, another
// organization's 404) is the call's. A later section is read only when the token carries its
// capability, so a refusal never reaches the audit log; one it does not carry is named in
// skipped, never silently missing. Each section keeps sectionItems items.

// sectionItems is the most items a section of a composite tool answers.
const sectionItems = 20

// searchPages is the most pages of pageSize a search reads per kind.
const searchPages = 5

// Skipped is a section the token may not read, and the capability that would read it.
type Skipped struct {
	Section    string                `json:"section"`
	Capability costfluent.Capability `json:"capability"`
}

// Section is up to sectionItems items of one list. More counts the items read past them, and
// MorePages is set when the API holds more than was read.
type Section[T any] struct {
	Items     []T  `json:"items"`
	More      int  `json:"more,omitempty"`
	MorePages bool `json:"more_pages,omitempty"`
}

func sectionOf[T any](items []T, morePages bool) *Section[T] {
	s := &Section[T]{Items: items, MorePages: morePages}
	if s.Items == nil {
		s.Items = []T{}
	}
	if len(s.Items) > sectionItems {
		s.More = len(s.Items) - sectionItems
		s.Items = s.Items[:sectionItems]
	}
	return s
}

// sections reads a composite tool's later sections in order: each runs only when the token carries
// its capability, and is otherwise named in skipped.
type sections struct {
	me      *costfluent.Me
	skipped []Skipped
}

func (s *sections) may(name string, capability costfluent.Capability) bool {
	if s.me.Can(capability) {
		return true
	}
	s.skipped = append(s.skipped, Skipped{Section: name, Capability: capability})
	return false
}

// Named is a saved object as a composite tool lists it.
type Named struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status,omitempty"`
}

// Connection is a cloud or source connection of the workspace and, when the token may read
// connections, its last sync.
type Connection struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Key            string  `json:"key,omitempty"`
	Status         string  `json:"status,omitempty"`
	LastSyncAt     *string `json:"last_sync_at,omitempty"`
	LastSyncStatus *string `json:"last_sync_status,omitempty"`
	IsSample       bool    `json:"is_sample,omitempty"`
}

// NextCall is a tool get_workspace_context suggests calling, and why.
type NextCall struct {
	Tool string `json:"tool"`
	Why  string `json:"why"`
}

// TokenContext is what the token is and what it is served.
type TokenContext struct {
	Type               string   `json:"type"`
	AgentWritesAllowed bool     `json:"agent_writes_allowed"`
	Tools              []string `json:"tools"`
}

// WorkspaceContext is a workspace at a glance: what it holds, what the token may do with it, the
// measures and groupings the cost reads take, and what to call next.
type WorkspaceContext struct {
	Workspace       costfluent.Workspace     `json:"workspace"`
	Token           TokenContext             `json:"token"`
	Measures        []string                 `json:"measures"`
	Amounts         []string                 `json:"amounts"`
	GroupBySlots    []string                 `json:"group_by_slots"`
	SampleData      string                   `json:"sample_data,omitempty"`
	Connections     *Section[Connection]     `json:"connections,omitempty"`
	CostReports     *Section[Named]          `json:"cost_reports,omitempty"`
	Dashboards      *Section[Named]          `json:"dashboards,omitempty"`
	Segments        *Section[Named]          `json:"segments,omitempty"`
	Budgets         *Section[Named]          `json:"budgets,omitempty"`
	CostAlerts      *Section[Named]          `json:"cost_alerts,omitempty"`
	BusinessMetrics *Section[BusinessMetric] `json:"business_metrics,omitempty"`
	TagPolicy       *costfluent.TagPolicy    `json:"tag_policy,omitempty"`
	Skipped         []Skipped                `json:"skipped,omitempty"`
	CallNext        []NextCall               `json:"call_next"`
}

// BusinessMetric is a business metric a unit cost can divide by.
type BusinessMetric struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Unit string `json:"unit"`
}

// sampleDataOnly is what get_workspace_context says when every connection it reads is the sample
// connection a new organization starts with.
const sampleDataOnly = "Every connection of this workspace is the sample connection a new organization starts with: " +
	"its costs are made up to show the product, not this organization's spend. Say so before reading any figure."

// costMeasures and costAmounts are what query_costs takes as measure and amount.
var (
	costMeasures = []string{"cost", "usage", "count", "normalizedUsage"}
	costAmounts  = []string{"effective", "billed", "list", "contracted"}
)

type WorkspaceContextInput struct {
	WorkspaceArg
}

func (h *handlers) getWorkspaceContext(ctx context.Context, in WorkspaceContextInput) (WorkspaceContext, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return WorkspaceContext{}, err
	}
	workspace, err := h.client.GetWorkspace(ctx, ws)
	if err != nil {
		return WorkspaceContext{}, err
	}
	tools := ToolNames(h.me)
	if tools == nil {
		tools = []string{}
	}
	out := WorkspaceContext{
		Workspace:    *workspace,
		Token:        TokenContext{Type: h.me.TokenType, AgentWritesAllowed: h.me.AgentWritesAllowed, Tools: tools},
		Measures:     costMeasures,
		Amounts:      costAmounts,
		GroupBySlots: costfluent.CostGroupDimensions(),
	}
	s := &sections{me: h.me}

	if out.Connections, err = h.connections(ctx, ws, s); err != nil {
		return WorkspaceContext{}, err
	}
	if s.may("cost_reports", costfluent.CapabilityViewCostReports) {
		resp, err := h.client.ListCostReportsPage(ctx, ws, nil, &costfluent.PageOptions{Page: 1, Limit: pageSize})
		if err != nil {
			return WorkspaceContext{}, err
		}
		out.CostReports = sectionOf(mapped(resp.Data, func(r costfluent.CostReport) Named { return Named{ID: r.ID, Name: r.Title} }), resp.Links.HasNextPage())
	}
	if s.may("dashboards", costfluent.CapabilityViewDashboards) {
		resp, err := h.client.ListDashboards(ctx, ws, &costfluent.PageOptions{Page: 1, Limit: pageSize})
		if err != nil {
			return WorkspaceContext{}, err
		}
		out.Dashboards = sectionOf(mapped(resp.Data, func(d costfluent.Dashboard) Named { return Named{ID: d.ID, Name: d.Title} }), resp.Links.HasNextPage())
	}
	if s.may("segments", costfluent.CapabilityViewCostAllocation) {
		resp, err := h.client.ListSegmentsPage(ctx, ws, &costfluent.PageOptions{Page: 1, Limit: pageSize})
		if err != nil {
			return WorkspaceContext{}, err
		}
		out.Segments = sectionOf(mapped(resp.Data, func(g costfluent.Segment) Named { return Named{ID: g.ID, Name: segmentName(g)} }), resp.Links.HasNextPage())
	}
	if s.may("budgets", costfluent.CapabilityViewBudgets) {
		resp, err := h.client.ListBudgets(ctx, ws, &costfluent.PageOptions{Page: 1, Limit: pageSize})
		if err != nil {
			return WorkspaceContext{}, err
		}
		out.Budgets = sectionOf(mapped(resp.Data, func(b costfluent.Budget) Named { return Named{ID: b.ID, Name: b.Name, Status: b.Status} }), resp.Links.HasNextPage())
	}
	if s.may("cost_alerts", costfluent.CapabilityViewCosts) {
		resp, err := h.client.ListCostAlerts(ctx, ws, &costfluent.PageOptions{Page: 1, Limit: pageSize})
		if err != nil {
			return WorkspaceContext{}, err
		}
		out.CostAlerts = sectionOf(mapped(resp.Data, func(a costfluent.CostAlert) Named { return Named{ID: a.ID, Name: a.Name, Status: a.Status} }), resp.Links.HasNextPage())
	}
	if s.may("business_metrics", costfluent.CapabilityViewCostReports) {
		resp, err := h.client.ListBusinessMetrics(ctx, ws, &costfluent.PageOptions{Page: 1, Limit: pageSize})
		if err != nil {
			return WorkspaceContext{}, err
		}
		out.BusinessMetrics = sectionOf(mapped(resp.Data, func(m costfluent.BusinessMetric) BusinessMetric {
			return BusinessMetric{ID: m.ID, Name: m.Name, Unit: m.Unit}
		}), resp.Links.HasNextPage())
	}
	if s.may("tag_policy", costfluent.CapabilityViewTags) {
		if out.TagPolicy, err = h.client.GetTagPolicy(ctx, ws); err != nil {
			return WorkspaceContext{}, err
		}
	}
	out.Skipped = s.skipped
	if out.Connections != nil && len(out.Connections.Items) > 0 &&
		!slices.ContainsFunc(out.Connections.Items, func(c Connection) bool { return !c.IsSample }) {
		out.SampleData = sampleDataOnly
	}
	out.CallNext = callNext(out, tools)
	return out, nil
}

// connections is the workspace's connections, each with its last sync when the token may read
// connections; without viewProviders the sync state is the skipped section connection_status.
func (h *handlers) connections(ctx context.Context, ws string, s *sections) (*Section[Connection], error) {
	links, err := h.client.ListWorkspaceProviders(ctx, ws)
	if err != nil {
		return nil, err
	}
	known := map[string]costfluent.Provider{}
	if len(links) > 0 && s.may("connection_status", costfluent.CapabilityViewProviders) {
		for page := 1; page <= searchPages; page++ {
			resp, err := h.client.ListProviders(ctx, &costfluent.PageOptions{Page: page, Limit: pageSize})
			if err != nil {
				return nil, err
			}
			for _, p := range resp.Data {
				known[p.ID] = p
			}
			if !resp.Links.HasNextPage() {
				break
			}
		}
	}
	return sectionOf(mapped(links, func(l costfluent.WorkspaceProvider) Connection {
		c := Connection{ID: l.ProviderID, Name: l.ProviderName}
		if l.ProviderKey != nil {
			c.Key = string(*l.ProviderKey)
		}
		if p, ok := known[l.ProviderID]; ok {
			c.Key, c.Status, c.LastSyncStatus, c.IsSample = string(p.Key), string(p.Status), p.LastSyncStatus, p.IsSample
			if p.LastSyncAt != nil {
				at := p.LastSyncAt.UTC().Format("2006-01-02T15:04:05Z")
				c.LastSyncAt = &at
			}
		}
		return c
	}), false), nil
}

// callNext is what the context suggests calling, each only when the token is served the tool.
func callNext(c WorkspaceContext, served []string) []NextCall {
	var next []NextCall
	add := func(tool, why string) {
		if slices.Contains(served, tool) && !slices.ContainsFunc(next, func(n NextCall) bool { return n.Tool == tool }) {
			next = append(next, NextCall{Tool: tool, Why: why})
		}
	}
	if c.Connections != nil {
		if len(c.Connections.Items) == 0 {
			add("get_collection_status", "the workspace has no connection, so it holds no cost yet")
		}
		if slices.ContainsFunc(c.Connections.Items, func(x Connection) bool {
			return x.LastSyncStatus != nil && strings.EqualFold(*x.LastSyncStatus, "failed")
		}) {
			add("get_collection_status", "a connection's last sync failed, so recent cost may be missing")
		}
	}
	if c.CostAlerts != nil && slices.ContainsFunc(c.CostAlerts.Items, func(a Named) bool { return a.Status == "triggered" }) {
		add("list_cost_alert_events", "a cost alert is triggered")
	}
	if c.CostReports != nil && len(c.CostReports.Items) == 0 {
		add("preview_cost_report", "the workspace has no saved report; a preview answers a question without saving one")
	}
	add("query_costs", "the workspace's cost by any of group_by_slots over a named range")
	if next == nil {
		next = []NextCall{}
	}
	return next
}

// segmentName is the words a segment is known by: its label, team, product and cost centre.
func segmentName(g costfluent.Segment) string {
	team := g.TeamLabel
	if g.TeamName != nil && *g.TeamName != "" {
		team = *g.TeamName
	}
	var parts []string
	for _, p := range []string{g.Label, team, g.Product, g.CostCentre} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " / ")
}

func mapped[T, U any](items []T, f func(T) U) []U {
	out := make([]U, 0, len(items))
	for _, item := range items {
		out = append(out, f(item))
	}
	return out
}

// Match is a saved object a search found, and its kind.
type Match struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SearchResult is the saved objects every word of the query matched, up to sectionItems per kind,
// and the kinds the token may not read.
type SearchResult struct {
	Matches []Match   `json:"matches"`
	More    int       `json:"more,omitempty"`
	Skipped []Skipped `json:"skipped,omitempty"`
}

type SearchSavedObjectsInput struct {
	Query string `json:"query" jsonschema:"the words to find; every word must appear in an object's name, case ignored"`
	WorkspaceArg
}

// searchKind is one kind search_saved_objects reads: its section, capability and the reader of up
// to searchPages pages of its matches. A paged kind hands the words to the API's search, so the pages
// hold matches rather than every object, and keeps matching them itself, so a server older than the
// tool, which ignores the search, still answers correctly.
type searchKind struct {
	name       string
	capability costfluent.Capability
	read       func(context.Context, *handlers, string, []string) ([]Match, error)
}

// maxAPISearch is the longest search or annotation text, in UTF-16 code units, the Public API takes; it
// refuses a longer one.
const maxAPISearch = 200

// apiSearch is the search a kind sends: the words, or nothing when they are longer than the API takes, so
// the kind reads its pages unsearched and matches the words itself, as against an older server. Those
// pages then hold every object rather than the matches, so a match past their cap is not found.
func apiSearch(words []string) string {
	search := strings.Join(words, " ")
	if len(utf16.Encode([]rune(search))) > maxAPISearch {
		return ""
	}
	return search
}

// searchKinds are the kinds in the order a search answers them; the first is the tool's capability.
var searchKinds = []searchKind{
	{"cost_reports", costfluent.CapabilityViewCostReports, func(ctx context.Context, h *handlers, ws string, words []string) ([]Match, error) {
		return pages(ctx, words, func(page int) ([]Match, bool, error) {
			resp, err := h.client.ListCostReportsPage(ctx, ws, nil, &costfluent.PageOptions{Page: page, Limit: pageSize, Search: apiSearch(words)})
			if err != nil {
				return nil, false, err
			}
			return mapped(resp.Data, func(r costfluent.CostReport) Match { return Match{"cost_report", r.ID, r.Title} }), resp.Links.HasNextPage(), nil
		})
	}},
	{"saved_filters", costfluent.CapabilityViewCostReports, func(ctx context.Context, h *handlers, ws string, words []string) ([]Match, error) {
		return pages(ctx, words, func(page int) ([]Match, bool, error) {
			resp, err := h.client.ListSavedFilters(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize, Search: apiSearch(words)})
			if err != nil {
				return nil, false, err
			}
			return mapped(resp.Data, func(f costfluent.SavedFilter) Match { return Match{"saved_filter", f.ID, f.Title} }), resp.Links.HasNextPage(), nil
		})
	}},
	{"folders", costfluent.CapabilityViewCostReports, func(ctx context.Context, h *handlers, ws string, words []string) ([]Match, error) {
		folders, err := h.client.ListFolders(ctx, ws)
		if err != nil {
			return nil, err
		}
		return matching(mapped(folders, func(f costfluent.Folder) Match { return Match{"folder", f.ID, f.Title} }), words), nil
	}},
	{"dashboards", costfluent.CapabilityViewDashboards, func(ctx context.Context, h *handlers, ws string, words []string) ([]Match, error) {
		return pages(ctx, words, func(page int) ([]Match, bool, error) {
			resp, err := h.client.ListDashboards(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize, Search: apiSearch(words)})
			if err != nil {
				return nil, false, err
			}
			return mapped(resp.Data, func(d costfluent.Dashboard) Match { return Match{"dashboard", d.ID, d.Title} }), resp.Links.HasNextPage(), nil
		})
	}},
	{"budgets", costfluent.CapabilityViewBudgets, func(ctx context.Context, h *handlers, ws string, words []string) ([]Match, error) {
		return pages(ctx, words, func(page int) ([]Match, bool, error) {
			resp, err := h.client.ListBudgets(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize, Search: apiSearch(words)})
			if err != nil {
				return nil, false, err
			}
			return mapped(resp.Data, func(b costfluent.Budget) Match { return Match{"budget", b.ID, b.Name} }), resp.Links.HasNextPage(), nil
		})
	}},
	{"segments", costfluent.CapabilityViewCostAllocation, func(ctx context.Context, h *handlers, ws string, words []string) ([]Match, error) {
		return pages(ctx, words, func(page int) ([]Match, bool, error) {
			resp, err := h.client.ListSegmentsPage(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize, Search: apiSearch(words)})
			if err != nil {
				return nil, false, err
			}
			return mapped(resp.Data, func(g costfluent.Segment) Match { return Match{"segment", g.ID, segmentName(g)} }), resp.Links.HasNextPage(), nil
		})
	}},
	{"virtual_tags", costfluent.CapabilityViewTags, func(ctx context.Context, h *handlers, ws string, words []string) ([]Match, error) {
		return pages(ctx, words, func(page int) ([]Match, bool, error) {
			resp, err := h.client.ListVirtualTags(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize, Search: apiSearch(words)})
			if err != nil {
				return nil, false, err
			}
			return mapped(resp.Data, func(v costfluent.VirtualTag) Match { return Match{"virtual_tag", v.ID, v.Key} }), resp.Links.HasNextPage(), nil
		})
	}},
	{"cost_alerts", costfluent.CapabilityViewCosts, func(ctx context.Context, h *handlers, ws string, words []string) ([]Match, error) {
		return pages(ctx, words, func(page int) ([]Match, bool, error) {
			resp, err := h.client.ListCostAlerts(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize, Search: apiSearch(words)})
			if err != nil {
				return nil, false, err
			}
			return mapped(resp.Data, func(a costfluent.CostAlert) Match { return Match{"cost_alert", a.ID, a.Name} }), resp.Links.HasNextPage(), nil
		})
	}},
	// The API matches an annotation's text itself, so one read finds what five pages might miss.
	{"annotations", costfluent.CapabilityViewCostReports, func(ctx context.Context, h *handlers, ws string, words []string) ([]Match, error) {
		resp, err := h.client.ListAnnotations(ctx, ws, &costfluent.ListAnnotationsOptions{
			IncludeResolved: true, Text: apiSearch(words), PageOptions: costfluent.PageOptions{Page: 1, Limit: pageSize},
		})
		if err != nil {
			return nil, err
		}
		return matching(mapped(resp.Data, func(a costfluent.Annotation) Match {
			var name []string
			for _, p := range []*string{a.Text, a.SourceName} {
				if p != nil && *p != "" {
					name = append(name, *p)
				}
			}
			return Match{"annotation", a.ID, strings.Join(name, " / ")}
		}), words), nil
	}},
	{"business_metrics", costfluent.CapabilityViewCostReports, func(ctx context.Context, h *handlers, ws string, words []string) ([]Match, error) {
		return pages(ctx, words, func(page int) ([]Match, bool, error) {
			resp, err := h.client.ListBusinessMetrics(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize, Search: apiSearch(words)})
			if err != nil {
				return nil, false, err
			}
			return mapped(resp.Data, func(m costfluent.BusinessMetric) Match {
				return Match{"business_metric", m.ID, m.Name + " (" + m.Unit + ")"}
			}), resp.Links.HasNextPage(), nil
		})
	}},
	{"report_subscriptions", costfluent.CapabilityViewCostReportSubscriptions, func(ctx context.Context, h *handlers, ws string, words []string) ([]Match, error) {
		return pages(ctx, words, func(page int) ([]Match, bool, error) {
			resp, err := h.client.ListCostReportSubscriptions(ctx, ws, "", &costfluent.PageOptions{Page: page, Limit: pageSize, Search: apiSearch(words)})
			if err != nil {
				return nil, false, err
			}
			return mapped(resp.Data, func(s costfluent.CostReportSubscription) Match { return Match{"report_subscription", s.ID, s.Name} }), resp.Links.HasNextPage(), nil
		})
	}},
}

// pages reads up to searchPages pages of one kind and keeps the matches.
func pages(ctx context.Context, words []string, read func(page int) ([]Match, bool, error)) ([]Match, error) {
	var found []Match
	for page := 1; page <= searchPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		items, more, err := read(page)
		if err != nil {
			return nil, err
		}
		found = append(found, matching(items, words)...)
		if !more {
			break
		}
	}
	return found, nil
}

// matching is the items whose name holds every word, case ignored.
func matching(items []Match, words []string) []Match {
	var out []Match
	for _, m := range items {
		name := strings.ToLower(m.Name)
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(name, w) }) {
			out = append(out, m)
		}
	}
	return out
}

func (h *handlers) searchSavedObjects(ctx context.Context, in SearchSavedObjectsInput) (SearchResult, error) {
	words := strings.Fields(strings.ToLower(in.Query))
	if len(words) == 0 {
		return SearchResult{}, errNoQuery
	}
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return SearchResult{}, err
	}
	out := SearchResult{Matches: []Match{}}
	s := &sections{me: h.me}
	for i, kind := range searchKinds {
		// The first kind is the tool's own capability, which the gate already holds.
		if i > 0 && !s.may(kind.name, kind.capability) {
			continue
		}
		found, err := kind.read(ctx, h, ws, words)
		if err != nil {
			return SearchResult{}, err
		}
		if len(found) > sectionItems {
			out.More += len(found) - sectionItems
			found = found[:sectionItems]
		}
		out.Matches = append(out.Matches, found...)
	}
	out.Skipped = s.skipped
	return out, nil
}

var errNoQuery = errors.New("query must name at least one word")
