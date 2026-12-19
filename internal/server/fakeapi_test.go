package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"unicode/utf16"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
)

const (
	orgID       = "org_aaaaaaaaaaaaaaaaaaaaaa"
	ownWS       = "ws_own"
	otherWS     = "ws_other"
	reportID    = "rpt_monthly"
	countingID  = "rpt_accounts_per_team" // a report that counts each team's sub-accounts
	foreignWS   = "ws_foreign"            // a workspace of another organization
	tokenSecret = "cfk_ws_s3cr3t-value-never-echoed"
)

var allCapabilities = []costfluent.Capability{
	costfluent.CapabilityViewWorkspace, costfluent.CapabilityViewCosts, costfluent.CapabilityViewCostReports, costfluent.CapabilityViewBudgets, costfluent.CapabilityViewAnomalies,
	costfluent.CapabilityViewSavingsItems, costfluent.CapabilityViewCostAllocation, costfluent.CapabilityViewTags, costfluent.CapabilityViewDashboards,
	costfluent.CapabilityViewCostReportSubscriptions, costfluent.CapabilityViewProviders, costfluent.CapabilityViewOrganization,
	costfluent.CapabilityManageTags,  // preview_virtual_tag reads behind it
	costfluent.CapabilityViewMembers, // list_delivery_channels reads behind it
}

// token is what the fake API knows about one API token, as GET /v1/me reports it.
type token struct {
	workspace    string // empty for an organization token
	capabilities []costfluent.Capability
}

// fakeAPI answers the Public API operations the tools call, enforcing a token's capabilities and
// workspace the way the Costfluent API does: a missing capability or another workspace
// is 403 forbidden in the ApiError shape, and a listing without a workspace is narrowed to a
// workspace token's own.
type fakeAPI struct {
	t      *testing.T
	tokens map[string]token

	mu       sync.Mutex
	auth     []string
	requests []*http.Request
	// exchanges are the requests as sent: their method, path, query, headers and JSON body.
	exchanges []exchange
	// agentWrites is the organization's setting letting AI agents write, which GET /v1/me reports
	// and which refuses a marked write while it is off, as the Public API does.
	agentWrites bool
	consoleURL  string // what GET /v1/me names as consoleUrl; none when empty, as an older API

	// override answers every request but /v1/me when set.
	override func(http.ResponseWriter, *http.Request) bool
}

// exchange is one request the fake API received.
type exchange struct {
	method, path string
	query        url.Values
	header       http.Header
	body         map[string]any
}

func (api *fakeAPI) setConsoleURL(u string) {
	api.mu.Lock()
	defer api.mu.Unlock()
	api.consoleURL = u
}

func (api *fakeAPI) setAgentWrites(on bool) {
	api.mu.Lock()
	defer api.mu.Unlock()
	api.agentWrites = on
}

func newFakeAPI(t *testing.T, tokens map[string]token) (*fakeAPI, *httptest.Server) {
	api := &fakeAPI{t: t, tokens: tokens}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	return api, srv
}

// refusableClient is a client of the fake API at baseURL for secret, and refuse, after which every
// request the client sends fails to connect, as a stopped API refuses it. A test makes the API
// unreachable with refuse rather than by closing its server: a closed server's port is free for any
// process to take, and go test ./... runs the packages' test binaries at once, so while the SDK
// backs off between retries another package's fake API can listen on that port and answer the
// "unreachable" call with its own 401.
func refusableClient(t *testing.T, baseURL, secret string) (*costfluent.Client, func()) {
	t.Helper()
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		t.Fatalf("http.DefaultTransport is a %T", http.DefaultTransport)
	}
	var refused atomic.Bool
	transport := base.Clone()
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if refused.Load() {
			tcp, err := net.ResolveTCPAddr(network, addr)
			if err != nil {
				return nil, err
			}
			return nil, &net.OpError{Op: "dial", Net: network, Addr: tcp, Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
		}
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	client := costfluent.NewClient(costfluent.WithAPIKey(secret), costfluent.WithBaseURL(baseURL),
		costfluent.WithHTTPClient(&http.Client{Transport: transport, Timeout: costfluent.DefaultTimeout}))
	return client, func() {
		refused.Store(true)
		// A kept-alive connection would still reach the API.
		transport.CloseIdleConnections()
	}
}

func problem(w http.ResponseWriter, status int, code, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type": "about:blank", "title": title, "status": status, "code": code, "detail": detail,
		"retryable": false, "traceId": "trace-1",
	})
}

func reply(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func (api *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			api.t.Errorf("%s %s: the body is not a JSON object: %s", r.Method, r.URL.Path, raw)
		}
	}
	api.mu.Lock()
	api.auth = append(api.auth, r.Header.Get("Authorization"))
	api.requests = append(api.requests, r)
	api.exchanges = append(api.exchanges, exchange{r.Method, r.URL.Path, r.URL.Query(), r.Header.Clone(), body})
	agentWrites, console := api.agentWrites, api.consoleURL
	api.mu.Unlock()

	secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	tok, known := api.tokens[secret]
	if !ok || !known {
		problem(w, http.StatusUnauthorized, "unauthorized", "Authentication Error", "The API token is invalid or expired")
		return
	}
	if r.URL.Path == "/v1/me" {
		me := map[string]any{"organizationId": orgID, "workspaceId": nil, "tokenType": "organization",
			"tokenName": "assistant", "capabilities": tok.capabilities, "agentWritesAllowed": agentWrites}
		if tok.workspace != "" {
			me["workspaceId"], me["tokenType"] = tok.workspace, "workspace"
		}
		if console != "" {
			me["consoleUrl"] = console
		}
		reply(w, me)
		return
	}
	// The API refuses a search or an annotation text past 200 UTF-16 code units, whatever the list.
	for _, param := range []string{"search", "text"} {
		if len(utf16.Encode([]rune(r.URL.Query().Get(param)))) > maxAPISearch {
			problem(w, http.StatusBadRequest, "validation_failed", "Validation Error", param+" is at most 200 characters.")
			return
		}
	}
	if api.override != nil && api.override(w, r) {
		return
	}
	if _, marked := r.Header[http.CanonicalHeaderKey(costfluent.AgentHeader)]; marked && !agentWrites &&
		r.Method != http.MethodGet && r.Method != http.MethodHead && !slices.Contains(readOnlyPosts, r.URL.Path) {
		problem(w, http.StatusForbidden, agentWritesDisabled, "Forbidden",
			"This organization does not let AI agents create and change objects")
		return
	}
	if template, ids := templated(r.URL.Path); r.Method != http.MethodGet || len(ids) > 0 && template != "/v1/cost-reports/{id}/data" && template != "/v1/cost-reports/{id}/sql" && template != "/v1/budgets/{id}/grid" && template != "/v1/bigquery/jobs/{id}" &&
		!strings.HasPrefix(template, "/v1/cost-reports/{id}/month-snapshots") && !strings.HasPrefix(template, "/v1/workspaces/{id}") {
		api.serveObject(w, r, tok, template, ids, body)
		return
	}

	// A workspace named in the path is the workspace the request reads, as workspaceId names it elsewhere.
	key := r.URL.Path
	if rest, ok := strings.CutPrefix(r.URL.Path, "/v1/workspaces/"); ok {
		id, sub, _ := strings.Cut(rest, "/")
		if id == foreignWS {
			problem(w, http.StatusNotFound, "not_found", "Resource Not Found", "Workspace not found")
			return
		}
		key = "/v1/workspaces/{id}"
		if sub != "" {
			key += "/" + sub
		}
		q := r.URL.Query()
		q.Set("workspaceId", id)
		r.URL.RawQuery = q.Encode()
	}
	need := map[string]costfluent.Capability{
		"/v1/costs/summary":                      costfluent.CapabilityViewCosts,
		"/v1/costs/forecast":                     costfluent.CapabilityViewCosts,
		"/v1/costs/change":                       costfluent.CapabilityViewCosts,
		"/v1/costs/change/movers":                costfluent.CapabilityViewCosts,
		"/v1/costs/change-tree":                  costfluent.CapabilityViewCosts,
		"/v1/costs/dimensions":                   costfluent.CapabilityViewCosts,
		"/v1/cost-estimates":                     costfluent.CapabilityViewCosts,
		"/v1/tag-keys":                           costfluent.CapabilityViewOrganization,
		"/v1/cost-filters/translate":             costfluent.CapabilityViewCosts,
		"/v1/allocation/rules":                   costfluent.CapabilityViewCostAllocation,
		"/v1/allocation/lookups":                 costfluent.CapabilityViewCostAllocation,
		"/v1/allocation/coverage":                costfluent.CapabilityViewCostAllocation,
		"/v1/providers/collection-status":        costfluent.CapabilityViewProviders,
		"/v1/entitlement":                        costfluent.CapabilityViewOrganization,
		"/v1/usage":                              costfluent.CapabilityViewOrganization,
		"/v1/workspaces/{id}":                    costfluent.CapabilityViewWorkspace,
		"/v1/workspaces/{id}/tag-policy":         costfluent.CapabilityViewTags,
		"/v1/workspace-providers":                costfluent.CapabilityViewWorkspace,
		"/v1/providers":                          costfluent.CapabilityViewProviders,
		"/v1/dashboards":                         costfluent.CapabilityViewDashboards,
		"/v1/segments":                           costfluent.CapabilityViewCostAllocation,
		"/v1/cost-alerts":                        costfluent.CapabilityViewCosts,
		"/v1/business-metrics":                   costfluent.CapabilityViewCostReports,
		"/v1/saved-filters":                      costfluent.CapabilityViewCostReports,
		"/v1/folders":                            costfluent.CapabilityViewCostReports,
		"/v1/virtual-tags":                       costfluent.CapabilityViewTags,
		"/v1/cost-report-subscriptions":          costfluent.CapabilityViewCostReportSubscriptions,
		"/v1/apps":                               costfluent.CapabilityViewMembers,
		"/v1/teams":                              costfluent.CapabilityViewMembers,
		"/v1/workspaces":                         costfluent.CapabilityViewWorkspace,
		"/v1/costs":                              costfluent.CapabilityViewCosts,
		"/v1/cost-reports":                       costfluent.CapabilityViewCostReports,
		"/v1/cost-reports/" + reportID + "/data": costfluent.CapabilityViewCosts,
		"/v1/cost-reports/" + reportID + "/sql":  costfluent.CapabilityViewCosts,
		"/v1/cost-reports/" + reportID + "/month-snapshots":         costfluent.CapabilityViewCosts,
		"/v1/cost-reports/" + reportID + "/month-snapshots/2026-11": costfluent.CapabilityViewCosts,
		"/v1/annotations":           costfluent.CapabilityViewCostReports,
		"/v1/change-events":         costfluent.CapabilityViewCostReports,
		"/v1/events":                costfluent.CapabilityViewWorkspace,
		"/v1/budgets":               costfluent.CapabilityViewBudgets,
		"/v1/budgets/bud_1/grid":    costfluent.CapabilityViewBudgets,
		"/v1/anomalies":             costfluent.CapabilityViewAnomalies,
		"/v1/savings-items":         costfluent.CapabilityViewSavingsItems,
		"/v1/commitments":           costfluent.CapabilityViewCosts,
		"/v1/commitments/coverage":  costfluent.CapabilityViewCosts,
		"/v1/kubernetes/efficiency": costfluent.CapabilityViewCosts,
		"/v1/bigquery/jobs":         costfluent.CapabilityViewCosts,
		"/v1/bigquery/jobs/job_1":   costfluent.CapabilityViewCosts,
	}[key]
	if need == "" {
		// The Public API's answer to a path no operation serves; not_found would read as a missing object.
		problem(w, http.StatusNotFound, "operation_not_found", "Resource Not Found", "no such route in the fake API: "+r.URL.Path)
		return
	}
	if !slices.Contains(tok.capabilities, need) {
		problem(w, http.StatusForbidden, "forbidden", "Authentication Error", "API token lacks capability: "+string(need))
		return
	}
	ws := r.URL.Query().Get("workspaceId")
	if tok.workspace != "" {
		if ws != "" && ws != tok.workspace {
			problem(w, http.StatusForbidden, "forbidden", "Authentication Error", "Workspace token cannot access other workspaces")
			return
		}
		ws = tok.workspace
	}
	q := r.URL.Query()
	for param, values := range enums[r.URL.Path] {
		if v := q.Get(param); v != "" && !slices.Contains(values, v) {
			problem(w, http.StatusBadRequest, "validation_failed", "Validation Error",
				fmt.Sprintf("%s must be one of %s", param, strings.Join(values, ", ")))
			return
		}
	}

	switch key {
	case "/v1/costs/forecast":
		reply(w, map[string]any{"isAvailable": true, "currentMonthActual": "100.00000000", "currentMonthForecast": "150.00000000",
			"method": "linear", "currency": "USD", "forecast": []any{}, "unconverted": []any{}})
	case "/v1/costs/change":
		reply(w, fakeCostChange(ws, q))
	case "/v1/costs/change/movers":
		reply(w, map[string]any{"currentStart": "2026-10-22", "currentEnd": "2026-11-20", "previousStart": "2026-09-22",
			"previousEnd": "2026-10-21", "currency": "USD", "accounts": []any{}, "unconverted": []any{},
			"services": []map[string]any{{"value": "AmazonEC2 in " + ws, "currentCost": "150.00000000", "previousCost": "100.00000000",
				"change": "50.00000000", "changePercent": 50}}})
	case "/v1/costs/change-tree":
		reply(w, map[string]any{"workspaceId": ws, "currentStart": q.Get("startDate"), "currentEnd": q.Get("endDate"),
			"previousStart": "2026-09-01", "previousEnd": "2026-09-30", "currency": "USD", "unconverted": []any{}, "truncated": false,
			"nodes": []map[string]any{{"direction": "increase", "depth": 1, "cost": "150.00000000", "previousCost": "100.00000000",
				"change": "50.00000000", "path": []map[string]any{{"dimension": "ServiceName", "value": "AmazonEC2 in " + ws}}}}})
	case "/v1/costs/dimensions":
		reply(w, map[string]any{"workspaceId": ws, "dimension": q.Get("dimension"), "currency": "USD", "hasMore": false,
			"values": []map[string]any{{"value": "AmazonEC2 in " + ws, "cost": "12.00000000"}}})
	case "/v1/cost-estimates":
		reply(w, listing(r, []map[string]any{fakeEstimate([]string{"cest_1"}, nil).(map[string]any)}))
	case "/v1/teams":
		// Each team as the API lists it, with members and their addresses the list never carries, so
		// a tool that passed them on would show them.
		reply(w, listing(r, []map[string]any{
			{"id": "team_everyone", "name": "Everyone", "visibility": "organization", "isSystemTeam": true, "memberCount": 12,
				"createdAt": "2026-01-01T00:00:00Z"},
			{"id": "team_1", "name": "Platform", "description": "Runs the clusters", "visibility": "organization", "isSystemTeam": false,
				"memberCount": 3, "createdAt": "2026-02-01T00:00:00Z",
				"members": []map[string]any{{"userId": "usr_1", "email": teamMemberEmail, "name": "Ana Platform"}}}}))
	case "/v1/apps":
		// Each channel as the API lists it, config redacted but present, and a signing secret the
		// list never carries, so a tool that passed either on would show it.
		reply(w, listing(r, []map[string]any{
			{"id": "app_slack", "key": "slack", "name": "#finops", "isEnabled": true, "createdAt": "2026-01-01T00:00:00Z",
				"config": map[string]any{"webhookUrl": channelConfig}, "signingSecret": channelSecret}}))
	case "/v1/tag-keys":
		reply(w, listing(r, []map[string]any{
			{"id": "tk_1", "key": "team", "providerKeys": []string{"team"}, "createdAt": "2026-01-01T00:00:00Z", "isHidden": false, "isPreferred": true}}))
	case "/v1/costs/summary":
		reply(w, map[string]any{"startDate": "2026-10-01", "endDate": "2026-10-31", "totalCost": "1234.50000000", "currency": "USD",
			"costChange": "34.50000000", "topServices": []map[string]any{{"serviceName": "AmazonEC2", "cost": "900.00000000"}},
			"workspace": ws})
	case "/v1/cost-filters/translate":
		reply(w, map[string]any{"filter": translatedFilter, "query": q.Get("filter")})
	case "/v1/allocation/rules":
		reply(w, listing(r, []map[string]any{
			{"id": "alr_1", "name": "rule in " + ws, "priority": 1, "segmentId": "seg_1", "isEnabled": true, "filter": heldRuleFilter}}))
	case "/v1/allocation/lookups":
		reply(w, listing(r, []map[string]any{
			{"id": "alk_1", "name": "lookup in " + ws, "keyField": "SubAccount", "entryCount": 1, "createdAt": "2026-01-01T00:00:00Z",
				"columns":  []map[string]any{{"name": "team", "defaultValue": "unowned", "preferTagKey": "team"}},
				"patterns": lookupPatterns}}))
	case "/v1/allocation/coverage":
		reply(w, map[string]any{"startDate": q.Get("startDate"), "endDate": q.Get("endDate"), "costBasis": q.Get("costBasis"),
			"currencies": []map[string]any{{"billingCurrency": "USD", "totalCost": "100.00000000", "unallocatedCost": "20.00000000", "coverage": 0.8,
				"segments": []map[string]any{}}}})
	case "/v1/providers/collection-status":
		reply(w, listing(r, []map[string]any{
			{"providerId": "prv_aws", "name": "AWS", "key": "aws", "status": "active", "cadence": "daily", "period": "day",
				"isLate": false, "awaitingFirstImport": false, "dataThrough": "2026-11-19"}}))
	case "/v1/entitlement":
		reply(w, map[string]any{"planCode": "growth", "planName": "Growth", "status": "active", "currency": "USD"})
	case "/v1/usage":
		reply(w, map[string]any{"periodStart": "2026-11-01", "currency": "USD", "trackedSpend": "1200.00000000", "connectionCount": 2})
	case "/v1/workspaces/{id}":
		reply(w, map[string]any{"id": ws, "name": "workspace " + ws, "currency": "USD", "timeZone": "UTC", "createdAt": "2026-01-01T00:00:00Z"})
	case "/v1/workspaces/{id}/tag-policy":
		reply(w, map[string]any{"rules": []map[string]any{{"accountIds": []string{}, "requiredKeys": []string{"team"}}}})
	case "/v1/workspace-providers":
		reply(w, listing(r, []map[string]any{
			{"id": "wsp_1", "workspaceId": ws, "providerId": "prv_aws", "providerName": "AWS " + ws, "providerKey": "aws"}}))
	case "/v1/providers":
		reply(w, listing(r, []map[string]any{
			{"id": "prv_aws", "key": "aws", "displayName": "AWS " + ws, "status": "active", "lastSyncAt": "2026-11-20T06:00:00Z",
				"lastSyncStatus": "failed", "syncFrequencyMinutes": 360, "enableAutomaticSyncing": true, "isSample": false}}))
	case "/v1/dashboards":
		reply(w, listing(r, []map[string]any{{"id": "dsh_1", "title": "dashboard in " + ws}}))
	case "/v1/segments":
		reply(w, listing(r, []map[string]any{
			{"id": "seg_1", "teamLabel": "platform", "product": "shop", "costCentre": "cc-1", "label": "segment in " + ws,
				"isShared": false, "createdAt": "2026-01-01T00:00:00Z"}}))
	case "/v1/cost-alerts":
		reply(w, listing(r, []map[string]any{
			{"id": "cal_1", "name": "alert in " + ws + " for egress", "status": "triggered"}}))
	case "/v1/business-metrics":
		reply(w, listing(r, []map[string]any{
			{"id": "bm_1", "name": "metric in " + ws, "unit": "egress gigabyte", "labelColumns": []string{}}}))
	case "/v1/saved-filters":
		reply(w, listing(r, []map[string]any{{"id": "sf_1", "title": "filter in " + ws}}))
	case "/v1/folders":
		reply(w, listing(r, []map[string]any{{"id": "fld_1", "title": "folder in " + ws}}))
	case "/v1/virtual-tags":
		reply(w, listing(r, []map[string]any{{"id": "vt_1", "key": "tag in " + ws}}))
	case "/v1/cost-report-subscriptions":
		reply(w, listing(r, []map[string]any{
			{"id": "sub_1", "costReportId": reportID, "name": "subscription in " + ws}}))
	case "/v1/workspaces":
		visible := []string{ownWS, otherWS}
		if tok.workspace != "" {
			visible = []string{tok.workspace}
		}
		var data []map[string]any
		for _, id := range visible {
			data = append(data, map[string]any{"id": id, "name": id, "currency": "USD", "timeZone": "UTC", "createdAt": "2026-01-01T00:00:00Z"})
		}
		reply(w, map[string]any{"links": twoPages(r), "data": data})
	case "/v1/costs":
		// The API reads a window by name or by its two dates, and refuses custom by name, a date
		// beside a name, and a read with neither, each with 400 naming the field, in the API's words.
		var field, reason string
		switch named := q.Get("dateInterval"); {
		case named == customInterval:
			field, reason = "dateInterval", "dateInterval custom is not taken here; send startDate and endDate instead."
		case named != "" && q.Has("startDate"):
			field, reason = "startDate", "startDate and endDate are sent only without dateInterval."
		case named != "" && q.Has("endDate"):
			field, reason = "endDate", "startDate and endDate are sent only without dateInterval."
		case named == "" && q.Get("startDate") == "":
			field, reason = "startDate", "startDate is required unless dateInterval is sent."
		case named == "" && q.Get("endDate") == "":
			field, reason = "endDate", "endDate is required unless dateInterval is sent."
		}
		if field != "" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type": "about:blank", "title": "Validation Failed", "status": http.StatusBadRequest, "code": "validation_failed",
				"retryable": false, "traceId": "trace-1",
				"errors": []map[string]any{{"name": field, "reason": reason}},
			})
			return
		}
		var interval any
		if named := q.Get("dateInterval"); named != "" {
			interval = named
		}
		dims := map[string]string{"workspace": ws}
		for _, g := range r.URL.Query()["groupBy"] {
			dims[g] = "value-of-" + g
		}
		reply(w, map[string]any{
			"links": map[string]any{"self": "/v1/costs", "next": "/v1/costs?page=2"},
			"data":  []map[string]any{{"date": "2026-10-01", "cost": "12.50000000", "currency": "USD", "dimensions": dims}},
			"meta": map[string]any{"startDate": r.URL.Query().Get("startDate"), "endDate": r.URL.Query().Get("endDate"),
				"dateInterval": interval, "timeZone": "UTC",
				"granularity": "day", "totalRecords": 2, "totalCost": "25.00000000", "currency": "USD"},
		})
	case "/v1/cost-reports":
		reply(w, map[string]any{"links": twoPages(r),
			"data": []map[string]any{{"id": reportID, "title": "report in " + ws, "chartType": "bar", "dateBin": "day",
				"dateInterval": "thisMonth", "groupBy": []any{}, "settings": map[string]any{}, "isDefault": true}}})
	case "/v1/cost-reports/" + reportID + "/data":
		reply(w, fakeReportData(ws))
	case "/v1/cost-reports/" + reportID + "/sql":
		reply(w, map[string]any{"dialect": r.URL.Query().Get("dialect"),
			"sql": "-- " + ws + "\nSELECT 1 FROM focus_costs", "unsupported": []any{}})
	case "/v1/cost-reports/" + reportID + "/month-snapshots":
		reply(w, map[string]any{"links": map[string]any{"self": r.URL.Path}, "data": []map[string]any{
			{"month": "2026-11", "recordedAt": "2026-12-16T00:50:00Z", "total": "1000.00000000", "currency": "USD"}}})
	case "/v1/cost-reports/" + reportID + "/month-snapshots/2026-11":
		reply(w, map[string]any{"month": "2026-11", "recordedAt": "2026-12-16T00:50:00Z", "total": "1000.00000000",
			"currency": "USD", "conversionNotes": []string{},
			"rows":        []map[string]any{{"keys": []string{"recorded in " + ws}, "isOther": false, "cost": "1000.00000000"}},
			"stillReread": []any{},
			"movedBy":     map[string]any{"restated": []any{}, "rules": []any{}, "definitionChanged": true}})
	case "/v1/annotations":
		reply(w, map[string]any{"links": twoPages(r), "data": []map[string]any{
			{"id": "ann_note", "date": "2026-10-20", "source": "manual", "text": "note in " + ws,
				"costReportIds": []string{reportID}, "createdByUserId": "usr_1", "createdAt": "2026-10-21T08:00:00Z"},
			{"id": "ann_firing", "date": "2026-10-22", "source": "budgetAlert", "costReportIds": []string{reportID},
				"budgetId": "bud_1", "sourceName": "budget in " + ws, "thresholdPercent": 80, "thresholdBasis": "forecast",
				"createdAt": "2026-10-22T00:05:00Z"}}})
	case "/v1/budgets":
		reply(w, map[string]any{"links": twoPages(r),
			"data": []map[string]any{{"id": "bud_1", "name": "budget in " + ws, "amount": "100.00000000", "currency": "USD",
				"startDate": "2026-01-01", "intervalCount": 1, "intervalUnit": "month", "status": "active", "state": "onTrack",
				"currentSpend": "40.00000000", "budgetedToDate": "45.00000000", "costAmount": "contracted",
				"unconverted": []map[string]any{{"currency": "EUR", "amount": "12.34567890"}}, "historyFloor": "2026-04-06"}}})
	case "/v1/budgets/bud_1/grid":
		// The grid route names the budget alone and holds no workspace; the tool reads the
		// workspace's list first, which refuses another workspace.
		if q.Get("periods") != "2" {
			problem(w, http.StatusBadRequest, "validation_failed", "Validation Error", "periods was not sent")
			return
		}
		reply(w, map[string]any{"budgetId": "bud_1", "name": "budget", "currency": "USD",
			"periods": []map[string]any{{"startDate": "2026-10-01", "endDate": "2026-10-31"}},
			"rows": []map[string]any{
				{"kind": "total", "cells": []map[string]any{{"budget": "100.00000000", "actual": "40.00000000", "delta": "-60.00000000", "spendAvailability": "computed"}}},
				{"kind": "line", "value": "line in " + ownWS, "cells": []map[string]any{{"budget": "40.00000000"}}},
			}})
	case "/v1/anomalies":
		var data []map[string]any
		for _, id := range []string{ownWS, otherWS} {
			if ws == "" || id == ws {
				data = append(data, map[string]any{"id": "anm_" + id, "workspaceId": id, "providerId": "prv_1",
					"anomalyDate": "2026-10-10", "serviceName": "AmazonEC2", "anomalyType": "spike", "severity": "high",
					"expectedCost": "10.00000000", "actualCost": "30.00000000", "deviationPercent": 200, "currency": "USD", "status": "open"})
			}
		}
		reply(w, map[string]any{"links": twoPages(r), "data": data})
	case "/v1/savings-items":
		reply(w, map[string]any{"links": twoPages(r), "data": []map[string]any{{
			"id": "sav_1", "title": "finding in " + ws, "evidence": "CPU under 5% for 30 days", "estimatedMonthlySaving": "120.50000000",
			"currency": "USD", "costBasis": "onDemand", "owner": "platform", "confidence": "high", "risk": "low", "effort": "low",
			"status": "open", "source": "awsCostOptimizationHub", "kind": "rightsizing", "resource": "i-0abc",
			"createdAt": "2026-10-01T00:00:00Z"}}})
	case "/v1/commitments":
		reply(w, map[string]any{"links": twoPages(r), "data": []map[string]any{{
			"id": "ri-0abc", "providerId": "prv_1", "providerName": "AWS production", "provider": "aws", "type": "ReservedInstance",
			"description": "commitment in " + ws, "account": "111111111111", "region": "eu-central-1", "service": "Amazon EC2",
			"status": "expiring", "providerStatus": "Active", "endsAt": "2026-11-15T00:00:00Z", "daysUntilExpiry": 21, "termYears": 1,
			"paymentOption": "No Upfront", "hourlyCommitment": "0.25000000", "utilizationPercentage": 87.5, "unusedCost": "22.50000000",
			"currency": "USD", "utilizationFrom": "2026-09-25", "utilizationTo": "2026-10-24", "lastReadAt": "2026-10-25T00:00:00Z"}}})
	case "/v1/change-events":
		reply(w, map[string]any{"links": twoPages(r), "data": []map[string]any{
			{"kind": "deployment", "subject": "change in " + ws, "label": "production",
				"url": "https://github.com/acme/shop/deployments", "occurredAt": "2026-10-20T14:30:00Z"},
			{"kind": "commitmentStarted", "subject": "Production RIs", "label": "ReservedInstance", "occurredAt": "2026-10-12T00:00:00Z"}}})
	case "/v1/events":
		reply(w, map[string]any{"links": twoPages(r), "data": []map[string]any{{
			"id": "evt_1", "type": "budget_alert", "occurredAt": "2026-11-20T12:00:00Z", "workspaceId": ws,
			"data": map[string]any{"budget_id": "bud_1", "threshold_percent": 80}}}})
	case "/v1/commitments/coverage":
		figures := map[string]any{"provider": "aws-" + ws, "coveredOnDemandCost": "80.00000000", "eligibleOnDemandCost": "100.00000000",
			"actualCost": "60.00000000", "usedCommitment": "60.00000000", "unusedCommitment": "5.00000000",
			"coveragePercent": 80, "effectiveSavingsRatePercent": 40, "utilizationPercent": 92.3}
		bin := map[string]any{"date": "2026-10-01"}
		maps.Copy(bin, figures)
		reply(w, map[string]any{"currency": "USD", "granularity": q.Get("granularity"), "data": []map[string]any{bin},
			"totals": []map[string]any{figures}, "historyFloor": "2026-04-06",
			"unconverted": []map[string]any{{"currency": "EUR", "amount": "12.34567890"}}})
	case "/v1/kubernetes/efficiency":
		reply(w, map[string]any{"currency": "USD", "level": q.Get("level"), "truncated": true, "unconverted": []any{},
			"rows": []map[string]any{{"cluster": "cluster-" + ws, "cost": "300.00000000", "idleCost": "75.00000000",
				"cpu":    map[string]any{"requested": 720, "used": 180, "peak": 400, "usedPercent": 25, "peakPercent": 55.6},
				"memory": map[string]any{"requested": 2880, "used": 1440, "peak": 2000, "usedPercent": 50, "peakPercent": 69.4}}}})
	case "/v1/bigquery/jobs":
		reply(w, map[string]any{"currency": "USD", "rows": []map[string]any{fakeBigQueryJob(ws)}, "truncated": true,
			"total":           map[string]any{"jobs": 900, "cost": "100.00000000", "jobsWithoutCost": 0},
			"failedOrStopped": map[string]any{"jobs": 1, "cost": "10.00000000", "jobsWithoutCost": 0},
			"unmatchedCost":   "7.00000000", "unconverted": []any{},
			"projects": []map[string]any{{"project": "shop", "location": "EU", "outcome": "collected", "collectedAt": "2026-10-20T03:00:00Z"}}})
	case "/v1/bigquery/jobs/job_1":
		reply(w, map[string]any{"currency": "USD", "job": fakeBigQueryJob(ws), "live": map[string]any{
			"outcome": "read", "statement": "SELECT total FROM shop.orders", "readsOtherTables": false,
			"tables": []map[string]any{{"project": "shop", "dataset": "shop", "table": "orders"}},
			"stages": []map[string]any{{"name": "S00: Input", "slotMs": 5, "recordsRead": 7, "recordsWritten": 1, "shuffleBytes": 0}}}})
	default:
		panic(fmt.Sprintf("unrouted %s", r.URL.Path))
	}
}

// fakeBigQueryJob is the one job of ws, whose label names ws so an answer tells whose it is.
func fakeBigQueryJob(ws string) map[string]any {
	return map[string]any{"jobs": 1, "cost": "60.00000000", "jobsWithoutCost": 0, "slotHours": 3, "tebibytesBilled": 6,
		"computeIntensity": 0.5, "durationMs": 4200,
		"job": map[string]any{"project": "shop", "location": "EU", "jobId": "job_1", "createdAt": "2026-10-19T12:00:00Z",
			"statementType": "SELECT", "onReservation": false, "cacheHit": false, "labels": map[string]any{"node_id": "orders in " + ws}}}
}

// enums are the values the API takes for each enum parameter of a route. It refuses any other with a
// 400 naming them, as the Public API's enum validation does; coverage refuses cumulative.
var enums = map[string]map[string][]string{
	"/v1/savings-items": {
		"tab":    {"toReview", "inProgress", "verified", "closed"},
		"source": {"operator", "awsCostOptimizationHub", "azureAdvisor", "gcpRecommender", "curated", "billingAnalysis", "kubernetesAnalysis", "awsCostExplorer"},
		"kind":   {"rightsizing", "idle", "generational", "storage", "commitmentPurchase", "extendedSupport", "pricingTier", "dataTransfer", "other"},
		"sort":   {"newest", "largestSaving"},
	},
	"/v1/commitments":           {"status": {"active", "expiring", "expired", "unknown"}},
	"/v1/commitments/coverage":  {"granularity": {"day", "week", "month", "quarter"}},
	"/v1/kubernetes/efficiency": {"level": {"cluster", "namespace", "workload"}},
	"/v1/bigquery/jobs":         {"sort": {"cost", "intensity"}},
}

// listing is a listing two pages long whose rows are all on page 1, so a list tool reads one page
// and names the next, and a reader that walks every page reads each row once.
func listing(r *http.Request, rows []map[string]any) map[string]any {
	if p := r.URL.Query().Get("page"); p != "" && p != "1" {
		rows = []map[string]any{}
	}
	return map[string]any{"links": twoPages(r), "data": rows}
}

// onePage are the links of a listing that fits one page.
func onePage(r *http.Request) map[string]any {
	return map[string]any{"self": r.URL.Path}
}

// twoPages are the links of a listing two pages long: page 1 names the next, page 2 none.
func twoPages(r *http.Request) map[string]any {
	links := map[string]any{"self": r.URL.Path}
	if r.URL.Query().Get("page") == "1" {
		links["next"] = r.URL.Path + "?page=2"
	}
	return links
}

// lastQuery is the query of the last request the fake API received for path.
func (api *fakeAPI) lastQuery(path string) url.Values {
	api.mu.Lock()
	defer api.mu.Unlock()
	for i := len(api.requests) - 1; i >= 0; i-- {
		if api.requests[i].URL.Path == path {
			return api.requests[i].URL.Query()
		}
	}
	return nil
}

func (api *fakeAPI) requestCount(path string) int {
	api.mu.Lock()
	defer api.mu.Unlock()
	n := 0
	for _, r := range api.requests {
		if r.URL.Path == path {
			n++
		}
	}
	return n
}

// templated is path with each object ID, a segment holding an underscore, replaced by {id}, and
// those IDs in order.
func templated(path string) (string, []string) {
	segments := strings.Split(path, "/")
	var ids []string
	for i, s := range segments {
		if strings.Contains(s, "_") {
			ids = append(ids, s)
			segments[i] = "{id}"
		}
	}
	return strings.Join(segments, "/"), ids
}

// objects are the workspace each object the write routes know lives in. An ID ending _foreign is
// another organization's, which the API does not find.
var objects = map[string]string{
	reportID: ownWS, countingID: ownWS, "rpt_other": otherWS, "rpt_new": ownWS,
	"bud_1": ownWS, "bud_other": otherWS,
	"cal_1": ownWS, "cal_other": otherWS, "cal_new": ownWS, "cal_copy": ownWS,
	"alrt_evt_1": ownWS, "alrt_evt_other": otherWS, markedFiring: ownWS,
	"dsh_1": ownWS, "dsh_other": otherWS, "dsh_new": ownWS, "wdg_new": ownWS, "wdg_1": ownWS, unitCostWidget: ownWS, "cest_1": ownWS,
	"anm_" + ownWS: ownWS, "anm_" + otherWS: otherWS,
	"sav_1": ownWS, "sav_other": otherWS, closedFinding: ownWS,
	"vt_1": ownWS, "vt_other": otherWS, "seg_1": ownWS, "seg_other": otherWS, "ann_note": ownWS, workspaceNote: ownWS, "ann_other": otherWS, fullMetric: ownWS, "sub_1": ownWS, "sub_other": otherWS, "sub_new": ownWS, busySubscription: ownWS, "team_1": ownWS, ownWS: ownWS, otherWS: otherWS, "run_1": ownWS, "run_other": otherWS, "vt_new": ownWS, "alr_1": ownWS, "alr_other": otherWS, "alk_1": ownWS, "alk_other": otherWS, "bm_1": ownWS, "bm_other": otherWS, "prv_aws": ownWS,
}

// readOnlyPosts are the POSTs the API answers an agent's call to while agent writes are off: each
// preview reads and stores nothing, which the API marks read-only.
var readOnlyPosts = []string{"/v1/allocation/trace", "/v1/cost-reports/preview", "/v1/allocation/rules/preview", "/v1/virtual-tags/preview", "/v1/cost-alerts/preview",
	"/v1/cost-report-subscriptions/preview"}

// markedFiring is a cost alert firing already marked expected, which a second mark is refused
// with the API's 409 conflict.
const markedFiring = "alrt_evt_marked"

// closedFinding is a savings finding already closed, whose status and owner every write is
// refused with the API's 409 conflict.
const closedFinding = "sav_closed"

// lookupPatterns are the fake lookup table's patterns, the narrower one first as the API tries them.
var lookupPatterns = []map[string]any{
	{"pattern": "^prod-data-", "values": []string{"data"}, "validUntil": "2026-10-01"},
	{"pattern": "^prod-", "values": []string{"platform"}},
}

// translatedFilter is the document the fake API translates every CQL filter to, in the clause-array
// shape the Public API writes.
const translatedFilter = `[{"field":"Provider","operator":"In","values":["aws"]}]`

// objectETag is the version every object the fake API reads by ID carries.
const objectETag = `"v1"`

// objectRoute is one operation on an object: the capabilities it needs and its answer.
type objectRoute struct {
	need   []costfluent.Capability
	status int
	answer func(ids []string, body map[string]any) any // nil answers no body
}

// channelConfig and channelSecret are what a channel the fake API lists holds that a tool never
// passes on.
const (
	channelConfig = "https://hooks.slack.example/services/T000/B000/secret-path"
	channelSecret = "whsec_fake_signing_secret"
)

// workspaceNote is the ID of the one note the fake API holds on the whole workspace, naming no report.
const workspaceNote = "ann_workspace"

// heldNote is the note the fake API reads by ID: a manual note on the monthly report, or for
// workspaceNote one on the whole workspace, whose report list the API leaves out.
func heldNote(id string) map[string]any {
	if id == workspaceNote {
		return map[string]any{"id": id, "date": "2026-10-20", "source": "manual", "text": "held text",
			"wholeWorkspace": true, "tags": []string{}, "context": []any{}, "createdAt": "2026-10-20T08:00:00Z"}
	}
	return map[string]any{"id": id, "date": "2026-10-20", "source": "manual", "text": "held text", "costReportIds": []string{reportID},
		"wholeWorkspace": false, "tags": []string{"release"}, "context": []any{}, "createdAt": "2026-10-20T08:00:00Z"}
}

// deliveryPreview is a delivery as the API answers a preview or a past run: its subject, figures and sections.
func deliveryPreview(appKey, language, subject string) map[string]any {
	return map[string]any{"appKey": appKey, "language": language, "subject": subject,
		"figures": map[string]any{"period": "November 2026", "total": "1,204.50 USD", "change": "+4.2%", "dataThrough": "2026-11-30"},
		"rows":    []map[string]any{{"kind": "summary", "title": nil, "text": "Total 1,204.50 USD"}}, "linkOnly": false}
}

// teamMemberEmail is a member's address the fake API's team list carries, which no answer may hold.
const teamMemberEmail = "ana@example.test"

// busySubscription is a report subscription whose sends and resends the fake API refuses as the
// API does once an organization has spent its hourly budget of them: 429 with a wait past an hour's
// remainder, which the client returns at once.
const busySubscription = "sub_busy"

// fullMetric is a business metric whose import the fake API refuses as the API refuses a request
// past its bound on values, with 413.
const fullMetric = "bm_full"

// heldRuleFilter is the filter of the allocation rule the fake API lists.
const heldRuleFilter = `[{"field":"ServiceName","operator":"In","values":["Amazon EC2"]}]`

// heldTagRule is the rule every virtual tag the fake API reads holds.
var heldTagRule = map[string]any{"value": "held", "filter": `[{"field":"ServiceName","operator":"In","values":["Amazon S3"]}]`}

// fakeTagWrite answers a virtual tag update with the tag as the body leaves it.
func fakeTagWrite(ids []string, b map[string]any) any {
	tag := map[string]any{"id": ids[0], "key": "team", "rules": []map[string]any{heldTagRule}}
	for _, field := range []string{"key", "rules", "collapsedTagKeys", "defaultValue"} {
		if v, ok := b[field]; ok {
			tag[field] = v
		}
	}
	return tag
}

// unitCostWidget is the dashboard widget whose report charts a business metric.
const unitCostWidget = "wdg_unit"

// alsoNeedsFor are the capabilities an operation needs for some objects only, beside its route's.
var alsoNeedsFor = map[string]func(ids []string) []costfluent.Capability{
	"GET /v1/dashboards/{id}/widgets/{id}/data": func(ids []string) []costfluent.Capability {
		if ids[1] == unitCostWidget {
			return []costfluent.Capability{costfluent.CapabilityViewCostReports}
		}
		return nil
	},
}

var (
	fakeReport = func(ids []string, _ map[string]any) any {
		if ids[0] == countingID {
			return map[string]any{"id": ids[0], "title": "Accounts per team", "chartType": "table", "chartAxis": "date",
				"dateBin": "month", "dateInterval": "thisMonth", "groupBy": []any{map[string]any{"dimension": "Tag", "key": "team"}},
				"isDefault": false, "settings": map[string]any{"amortize": true, "measure": "count",
					"countOf": map[string]any{"dimension": "SubAccount", "key": nil}}}
		}
		return map[string]any{"id": ids[0], "title": "report " + ids[0], "chartType": "bar", "chartAxis": "date", "dateBin": "day",
			"dateInterval": "thisMonth", "groupBy": []any{}, "isDefault": false,
			"settings": map[string]any{"amortize": false, "unitCostMetricId": "bmt_requests", "unitCostLabelFilter": []map[string]any{
				{"key": "region", "values": []string{"eu"}}}, "comparisonStartDate": "2026-09-01", "comparisonEndDate": "2026-09-30"}}
	}
	fakeBudget = func(ids []string, _ map[string]any) any {
		id := "bud_new"
		if len(ids) > 0 {
			id = ids[0]
		}
		return map[string]any{"id": id, "name": "budget " + id, "amount": "100.00000000", "currency": "USD", "measure": "cost",
			"startDate": "2026-01-01", "intervalCount": 1, "intervalUnit": "month", "status": "active", "state": "onTrack",
			"spendAvailability": "computed", "createdAt": "2026-01-01T00:00:00Z",
			"alerts": []map[string]any{{"thresholdPercent": 80, "basis": "actual", "isTriggered": true}, {"thresholdPercent": 100, "basis": "forecast", "isTriggered": false}}}
	}
	fakeAlert = func(ids []string, _ map[string]any) any {
		return map[string]any{"id": ids[0], "name": "alert " + ids[0], "thresholdType": "absolute", "thresholdValue": "1000.00000000",
			"appIds": []string{"app_slack"}, "providerIds": []string{"prv_1"}, "evaluationFrequencyMinutes": 60, "status": "active",
			"createdAt": "2026-01-01T00:00:00Z"}
	}
	fakeDashboard = func(ids []string, _ map[string]any) any {
		return map[string]any{"id": ids[0], "title": "dashboard " + ids[0], "isDefault": false, "dateInterval": "last30Days", "dateBin": "day",
			"createdAt": "2026-01-01T00:00:00Z", "widgets": []map[string]any{
				{"id": "wdg_1", "type": "costReport", "costReportId": reportID, "display": "chart", "title": "top", "position": map[string]any{"x": 0, "y": 0, "w": 12, "h": 4}},
				{"id": "wdg_2", "type": "text", "content": "notes", "title": "notes", "position": map[string]any{"x": 6, "y": 4, "w": 6, "h": 3}}}}
	}
	fakeEstimate = func(ids []string, _ map[string]any) any {
		return map[string]any{"id": ids[0], "workspaceId": ownWS, "repository": "shop/infra", "source": "infracost", "currency": "USD",
			"state": "proposed", "resourceCount": 1, "createdAt": "2026-11-01T00:00:00Z",
			"planned": map[string]any{"monthlyCostBefore": "100.00000000", "monthlyCostAfter": "130.00000000", "monthlyChange": "30.00000000", "unpricedResources": 0}}
	}
	fakeReportData = func(keys ...string) map[string]any {
		return map[string]any{"summary": map[string]any{"totalCost": "99.00000000", "currency": "USD", "measure": "cost"},
			"series": []any{}, "breakdown": []map[string]any{{"keys": keys, "cost": "99.00000000", "percent": 100}}}
	}
	created = func(id string) func([]string, map[string]any) any {
		return func([]string, map[string]any) any { return map[string]any{"id": id, "title": "created"} }
	}
)

// objectRoutes are the write routes the tools call and the reads by ID they make around them.
var objectRoutes = map[string]objectRoute{
	"POST /v1/annotations": {[]costfluent.Capability{costfluent.CapabilityUpdateCostReport}, http.StatusCreated, func(_ []string, b map[string]any) any {
		return map[string]any{"id": "ann_new", "date": b["date"], "source": "manual", "text": b["text"], "costReportIds": b["costReportIds"],
			"createdAt": "2026-11-02T08:00:00Z"}
	}},
	"POST /v1/cost-reports":     {[]costfluent.Capability{costfluent.CapabilityCreateCostReport}, http.StatusCreated, created("rpt_new")},
	"GET /v1/cost-reports/{id}": {[]costfluent.Capability{costfluent.CapabilityViewCostReports}, http.StatusOK, fakeReport},
	"PUT /v1/cost-reports/{id}": {[]costfluent.Capability{costfluent.CapabilityUpdateCostReport}, http.StatusOK, fakeReport},
	"POST /v1/budgets":          {[]costfluent.Capability{costfluent.CapabilityCreateBudget}, http.StatusCreated, fakeBudget},
	"GET /v1/budgets/{id}":      {[]costfluent.Capability{costfluent.CapabilityViewBudgets}, http.StatusOK, fakeBudget},
	"GET /v1/allocation/lookups/{id}": {[]costfluent.Capability{costfluent.CapabilityViewCostAllocation}, http.StatusOK, func(ids []string, _ map[string]any) any {
		return map[string]any{"id": ids[0], "name": "lookup " + ids[0], "keyField": "SubAccount", "entryCount": 1, "createdAt": "2026-01-01T00:00:00Z",
			"columns":  []map[string]any{{"name": "team", "defaultValue": "unowned", "preferTagKey": "team"}},
			"entries":  []map[string]any{{"key": "123456789012", "values": []string{"search"}, "validFrom": "2026-03-01"}},
			"patterns": lookupPatterns}
	}},
	"PUT /v1/budgets/{id}":             {[]costfluent.Capability{costfluent.CapabilityUpdateBudget}, http.StatusOK, fakeBudget},
	"POST /v1/cost-alerts":             {[]costfluent.Capability{costfluent.CapabilityManageAlerts}, http.StatusCreated, created("cal_new")},
	"GET /v1/cost-alerts/{id}":         {[]costfluent.Capability{costfluent.CapabilityViewCosts}, http.StatusOK, fakeAlert},
	"PUT /v1/cost-alerts/{id}":         {[]costfluent.Capability{costfluent.CapabilityManageAlerts}, http.StatusOK, fakeAlert},
	"POST /v1/cost-alerts/{id}/pause":  {[]costfluent.Capability{costfluent.CapabilityManageAlerts}, http.StatusNoContent, nil},
	"POST /v1/cost-alerts/{id}/resume": {[]costfluent.Capability{costfluent.CapabilityManageAlerts}, http.StatusNoContent, nil},
	"POST /v1/cost-alerts/{id}/archive": {[]costfluent.Capability{costfluent.CapabilityManageAlerts}, http.StatusOK, func(ids []string, b map[string]any) any {
		alert, _ := fakeAlert(ids, b).(map[string]any)
		alert["archivedAt"] = "2026-12-01T10:00:00Z"
		return alert
	}},
	"POST /v1/cost-alerts/{id}/restore":   {[]costfluent.Capability{costfluent.CapabilityManageAlerts}, http.StatusOK, fakeAlert},
	"POST /v1/cost-alerts/{id}/duplicate": {[]costfluent.Capability{costfluent.CapabilityManageAlerts}, http.StatusCreated, created("cal_copy")},
	"POST /v1/cost-alerts/{id}/test":      {[]costfluent.Capability{costfluent.CapabilityManageAlerts}, http.StatusNoContent, nil},
	"POST /v1/cost-alerts/{id}/events/{id}/mark-expected": {[]costfluent.Capability{costfluent.CapabilityManageAlerts, costfluent.CapabilityUpdateCostReport},
		http.StatusOK, func(ids []string, _ map[string]any) any {
			return map[string]any{"event": map[string]any{"id": ids[1], "triggeredAt": "2026-11-20T07:30:00Z", "thresholdValue": "100.00000000",
				"actualValue": "150.00000000", "status": "acknowledged", "acknowledgedAt": "2026-11-21T09:00:00Z"},
				"reports": []map[string]any{{"id": reportID, "title": "EC2 spend"}}}
		}},
	"POST /v1/dashboards":     {[]costfluent.Capability{costfluent.CapabilityCreateDashboard}, http.StatusCreated, created("dsh_new")},
	"GET /v1/dashboards/{id}": {[]costfluent.Capability{costfluent.CapabilityViewDashboards}, http.StatusOK, fakeDashboard},
	"PUT /v1/dashboards/{id}": {[]costfluent.Capability{costfluent.CapabilityUpdateDashboard}, http.StatusOK, func(ids []string, b map[string]any) any {
		return map[string]any{"id": ids[0], "title": b["title"], "isDefault": false, "widgets": []any{},
			"createdAt": "2026-11-02T08:00:00Z"}
	}},
	"PUT /v1/dashboards/{id}/default": {[]costfluent.Capability{costfluent.CapabilityUpdateDashboard}, http.StatusOK, func(ids []string, b map[string]any) any {
		return map[string]any{"id": ids[0], "title": "dashboard", "isDefault": b["isDefault"], "widgets": []any{}, "createdAt": "2026-11-02T08:00:00Z"}
	}},
	"PUT /v1/dashboards/{id}/saved-filter": {[]costfluent.Capability{costfluent.CapabilityUpdateDashboard}, http.StatusOK, func(ids []string, b map[string]any) any {
		return map[string]any{"id": ids[0], "title": "dashboard", "isDefault": false, "savedFilterId": b["savedFilterId"], "widgets": []any{},
			"createdAt": "2026-11-02T08:00:00Z"}
	}},
	"PUT /v1/dashboards/{id}/widgets/{id}": {[]costfluent.Capability{costfluent.CapabilityUpdateDashboard}, http.StatusOK, func(ids []string, b map[string]any) any {
		widget := map[string]any{"id": ids[1], "type": "costReport", "costReportId": reportID, "display": "chart", "title": "widget " + ids[1],
			"position": map[string]any{"x": 0, "y": 7, "w": 6, "h": 4}}
		for _, field := range []string{"title", "display", "content", "position"} {
			if v, ok := b[field]; ok {
				widget[field] = v
			}
		}
		return widget
	}},
	"GET /v1/annotations/{id}": {[]costfluent.Capability{costfluent.CapabilityViewCostReports}, http.StatusOK, func(ids []string, _ map[string]any) any {
		return heldNote(ids[0])
	}},
	"PUT /v1/annotations/{id}": {[]costfluent.Capability{costfluent.CapabilityUpdateCostReport}, http.StatusOK, func(ids []string, b map[string]any) any {
		note := heldNote(ids[0])
		for _, field := range []string{"date", "text", "costReportIds"} {
			if v, ok := b[field]; ok {
				note[field] = v
			}
		}
		return note
	}},
	"POST /v1/annotations/{id}/resolve": {[]costfluent.Capability{costfluent.CapabilityUpdateCostReport}, http.StatusOK, func(ids []string, _ map[string]any) any {
		note := heldNote(ids[0])
		note["resolvedAt"] = "2026-12-10T09:00:00Z"
		return note
	}},
	"POST /v1/annotations/{id}/reopen": {[]costfluent.Capability{costfluent.CapabilityUpdateCostReport}, http.StatusOK, func(ids []string, _ map[string]any) any {
		return heldNote(ids[0])
	}},
	"POST /v1/business-metrics/{id}/values": {[]costfluent.Capability{costfluent.CapabilityManageBusinessMetrics}, http.StatusOK, func(_ []string, b map[string]any) any {
		values, _ := b["values"].([]any)
		return map[string]any{"created": len(values), "updated": 0, "unchanged": 0}
	}},
	"POST /v1/dashboards/{id}/widgets": {[]costfluent.Capability{costfluent.CapabilityViewCostReports, costfluent.CapabilityUpdateDashboard},
		http.StatusCreated, created("wdg_new")},
	"GET /v1/dashboards/{id}/widgets/{id}": {[]costfluent.Capability{costfluent.CapabilityViewDashboards}, http.StatusOK, func(ids []string, _ map[string]any) any {
		return map[string]any{"id": ids[1], "type": "costReport", "costReportId": reportID, "display": "chart", "title": "widget " + ids[1],
			"position": map[string]any{"x": 0, "y": 7, "w": 6, "h": 4}}
	}},
	"POST /v1/anomalies/{id}/acknowledge":   {[]costfluent.Capability{costfluent.CapabilityAcknowledgeAnomaly}, http.StatusNoContent, nil},
	"POST /v1/savings-items/{id}/accept":    {[]costfluent.Capability{costfluent.CapabilityRespondToSavingsItem}, http.StatusNoContent, nil},
	"POST /v1/savings-items/{id}/implement": {[]costfluent.Capability{costfluent.CapabilityRespondToSavingsItem}, http.StatusNoContent, nil},
	"POST /v1/savings-items/{id}/reject":    {[]costfluent.Capability{costfluent.CapabilityRespondToSavingsItem}, http.StatusNoContent, nil},
	"GET /v1/cost-alerts/{id}/events": {[]costfluent.Capability{costfluent.CapabilityViewCosts}, http.StatusOK, func(ids []string, _ map[string]any) any {
		return map[string]any{"links": map[string]any{"self": "/v1/cost-alerts/" + ids[0] + "/events", "next": "/v1/cost-alerts/" + ids[0] + "/events?page=2"},
			"data": []map[string]any{{"id": "alrt_evt_1", "status": "triggered", "triggeredAt": "2026-11-20T07:30:00Z",
				"thresholdValue": "100.00000000", "actualValue": "150.00000000"}}}
	}},
	"GET /v1/cost-estimates/{id}": {[]costfluent.Capability{costfluent.CapabilityViewCosts}, http.StatusOK, fakeEstimate},
	"POST /v1/cost-alerts/preview": {[]costfluent.Capability{costfluent.CapabilityViewCosts}, http.StatusOK, func(_ []string, b map[string]any) any {
		appKey, ok := b["appKey"].(string)
		if !ok {
			appKey = "email"
		}
		return map[string]any{"currency": "USD", "startDate": "2026-10-26", "endDate": "2026-12-09", "firingDays": 2, "notifications": 1,
			"days": []map[string]any{{"date": "2026-12-08", "actual": "150.00000000", "comparison": "100.00000000", "breached": true,
				"notifies": true, "suppressed": false}},
			"groupsLeftOut": false,
			"message": map[string]any{"day": "2026-12-08", "appKey": appKey, "language": "en",
				"subject": "EC2 crossed 100", "lines": []string{"Cost 150.00 USD"}, "linkLabel": "Open the report"}}
	}},
	"POST /v1/allocation/rules/preview": {[]costfluent.Capability{costfluent.CapabilityViewCostAllocation, costfluent.CapabilityViewCosts}, http.StatusOK, func(_ []string, b map[string]any) any {
		return []map[string]any{{"billingCurrency": "USD", "movedCost": "120.00000000", "movedRecordCount": 42, "coverageBefore": 0.5, "coverageAfter": 0.62,
			"matchedCost": "150.00000000", "claimedEarlier": []map[string]any{{"ruleId": "alr_1", "name": "rule in " + ownWS, "cost": "30.00000000"}},
			"segmentChanges": []map[string]any{{"name": "segment " + fmt.Sprint(b["segmentId"]), "costCentre": "cc-1", "allocatedBefore": "0.00000000",
				"allocatedAfter": "120.00000000", "delta": "120.00000000"}}}}
	}},
	"POST /v1/allocation/trace": {[]costfluent.Capability{costfluent.CapabilityViewCostAllocation}, http.StatusOK, func(_ []string, b map[string]any) any {
		row, _ := b["row"].(map[string]any)
		return map[string]any{
			"virtualTags": []map[string]any{{"virtualTagId": "vt_1", "key": "environment", "value": "production", "source": "collapsedKey",
				"tagKey": "env", "valueMapped": true}},
			"allocation": map[string]any{"ruleId": "alr_1", "ruleName": "rule in " + ownWS, "segmentId": "seg_1",
				"segmentName": "segment for " + fmt.Sprint(row["serviceName"]), "segmentShared": false},
		}
	}},
	"POST /v1/virtual-tags/preview": {[]costfluent.Capability{costfluent.CapabilityManageTags, costfluent.CapabilityViewCosts}, http.StatusOK, func(_ []string, b map[string]any) any {
		return map[string]any{"totalCost": "200.00000000", "currency": "USD", "startDate": "2026-11-10", "endDate": "2026-12-09",
			"values": []map[string]any{{"key": fmt.Sprint(b["key"]) + "=platform", "cost": "150.00000000"}, {"key": "", "cost": "50.00000000"}}, "rules": []any{}}
	}},
	"POST /v1/cost-reports/preview": {[]costfluent.Capability{costfluent.CapabilityViewCosts}, http.StatusOK, func(_ []string, b map[string]any) any {
		ws, _ := b["workspaceId"].(string)
		return fakeReportData(ws)
	}},
	"GET /v1/dashboards/{id}/widgets/{id}/data": {[]costfluent.Capability{costfluent.CapabilityViewDashboards, costfluent.CapabilityViewCosts},
		http.StatusOK, func(ids []string, _ map[string]any) any {
			return fakeReportData("widget " + ids[1])
		}},
	"GET /v1/virtual-tags/{id}": {[]costfluent.Capability{costfluent.CapabilityViewTags}, http.StatusOK, func(ids []string, _ map[string]any) any {
		return map[string]any{"id": ids[0], "key": "team", "rules": []map[string]any{heldTagRule}}
	}},
	"POST /v1/cost-report-subscriptions": {[]costfluent.Capability{costfluent.CapabilityManageCostReportSubscriptions}, http.StatusCreated, created("sub_new")},
	"GET /v1/cost-report-subscriptions/{id}": {[]costfluent.Capability{costfluent.CapabilityViewCostReportSubscriptions}, http.StatusOK, func(ids []string, _ map[string]any) any {
		return map[string]any{"id": ids[0], "costReportId": reportID, "name": "Weekly", "scheduleType": "weekly", "deliveryHour": 8,
			"timeZone": "Europe/Berlin", "appIds": []string{"app_slack"}, "isActive": true, "createdAt": "2026-10-01T00:00:00Z"}
	}},
	"PATCH /v1/cost-report-subscriptions/{id}": {[]costfluent.Capability{costfluent.CapabilityManageCostReportSubscriptions}, http.StatusOK, func(ids []string, b map[string]any) any {
		sub := map[string]any{"id": ids[0], "costReportId": reportID, "name": "Weekly", "scheduleType": "weekly", "deliveryHour": 8,
			"timeZone": "Europe/Berlin", "appIds": []string{"app_slack"}, "isActive": true, "createdAt": "2026-10-01T00:00:00Z"}
		for _, field := range []string{"name", "scheduleType", "deliveryHour", "timeZone", "appIds", "dayOfWeek", "dayOfMonth", "weekOfMonth", "blocks"} {
			if v, ok := b[field]; ok {
				sub[field] = v
			}
		}
		return sub
	}},
	"GET /v1/cost-report-subscriptions/{id}/runs": {[]costfluent.Capability{costfluent.CapabilityViewCostReportSubscriptions}, http.StatusOK, func(ids []string, _ map[string]any) any {
		path := "/v1/cost-report-subscriptions/" + ids[0] + "/runs"
		return map[string]any{"links": map[string]any{"self": path, "next": path + "?page=2"},
			"data": []map[string]any{{"id": "run_1", "at": "2026-12-08T08:00:00Z", "requested": false,
				"destinations": []map[string]any{{"appId": "app_slack", "appName": "#finops", "status": "failed", "attempts": 5,
					"maxAttempts": 5, "createdAt": "2026-12-08T08:00:00Z"}}}}}
	}},
	"GET /v1/cost-report-subscriptions/{id}/runs/{id}": {[]costfluent.Capability{costfluent.CapabilityViewCostReportSubscriptions, costfluent.CapabilityViewCosts}, http.StatusOK, func(_ []string, _ map[string]any) any {
		return deliveryPreview("email", "en", "Monthly cost: 1,204.50 USD")
	}},
	"POST /v1/cost-report-subscriptions/preview": {[]costfluent.Capability{costfluent.CapabilityViewCostReportSubscriptions, costfluent.CapabilityViewCosts, costfluent.CapabilityViewCostReports}, http.StatusOK, func(_ []string, b map[string]any) any {
		appKey, ok := b["appKey"].(string)
		if !ok {
			appKey = "email"
		}
		return deliveryPreview(appKey, "en", "Monthly cost: 1,310.00 USD")
	}},
	"POST /v1/cost-report-subscriptions/{id}/send": {[]costfluent.Capability{costfluent.CapabilityManageCostReportSubscriptions}, http.StatusOK, func(ids []string, _ map[string]any) any {
		return map[string]any{"id": ids[0], "costReportId": reportID, "name": "Weekly", "scheduleType": "weekly", "deliveryHour": 8,
			"timeZone": "Europe/Berlin", "appIds": []string{"app_slack"}, "isActive": true, "createdAt": "2026-10-01T00:00:00Z",
			"sendRequestedAt": "2026-12-10T09:00:00Z"}
	}},
	"POST /v1/cost-report-subscriptions/{id}/runs/{id}/resend": {[]costfluent.Capability{costfluent.CapabilityManageCostReportSubscriptions}, http.StatusOK, func(_ []string, b map[string]any) any {
		apps, _ := b["appIds"].([]any)
		return map[string]any{"resent": 1, "added": max(len(apps)-1, 0)}
	}},
	"PUT /v1/teams/{id}/workspaces/{id}/default-dashboard": {[]costfluent.Capability{costfluent.CapabilityManageWorkspaceAccess, costfluent.CapabilityViewDashboards}, http.StatusOK, func(ids []string, b map[string]any) any {
		return map[string]any{"workspaceId": ids[1], "workspaceName": ids[1], "accessLevel": "canView", "defaultDashboardId": b["dashboardId"]}
	}},
	"POST /v1/cost-report-subscriptions/{id}/activate":   {[]costfluent.Capability{costfluent.CapabilityManageCostReportSubscriptions}, http.StatusNoContent, nil},
	"POST /v1/cost-report-subscriptions/{id}/deactivate": {[]costfluent.Capability{costfluent.CapabilityManageCostReportSubscriptions}, http.StatusNoContent, nil},
	"POST /v1/virtual-tags":                              {[]costfluent.Capability{costfluent.CapabilityManageTags}, http.StatusCreated, created("vt_new")},
	"PATCH /v1/virtual-tags/{id}":                        {[]costfluent.Capability{costfluent.CapabilityManageTags}, http.StatusOK, fakeTagWrite},
	"POST /v1/segments":                                  {[]costfluent.Capability{costfluent.CapabilityManageCostAllocation}, http.StatusCreated, created("seg_new")},
	"PUT /v1/segments/{id}": {[]costfluent.Capability{costfluent.CapabilityManageCostAllocation}, http.StatusOK, func(ids []string, b map[string]any) any {
		return map[string]any{"id": ids[0], "product": b["product"], "isShared": false}
	}},
	"POST /v1/allocation/rules": {[]costfluent.Capability{costfluent.CapabilityManageCostAllocation}, http.StatusCreated, created("alr_new")},
	"PUT /v1/allocation/rules/{id}": {[]costfluent.Capability{costfluent.CapabilityManageCostAllocation}, http.StatusOK, func(ids []string, b map[string]any) any {
		return map[string]any{"id": ids[0], "name": b["name"], "priority": b["priority"], "filter": b["filter"], "segmentId": b["segmentId"],
			"isEnabled": b["isEnabled"], "costKind": "direct", "createdAt": "2026-10-01T00:00:00Z"}
	}},
	"POST /v1/allocation/rules/order": {[]costfluent.Capability{costfluent.CapabilityManageCostAllocation}, http.StatusOK, func(_ []string, b map[string]any) any {
		ids, _ := b["ruleIds"].([]any)
		rules := []map[string]any{}
		for i, id := range ids {
			rules = append(rules, map[string]any{"id": id, "name": fmt.Sprint("rule ", id), "priority": (i + 1) * 10, "segmentId": "seg_1",
				"isEnabled": true, "costKind": "direct", "filter": "[]", "createdAt": "2026-10-01T00:00:00Z"})
		}
		return rules
	}},
	"GET /v1/business-metrics/{id}/values": {[]costfluent.Capability{costfluent.CapabilityViewCostReports}, http.StatusOK, func(_ []string, _ map[string]any) any {
		return map[string]any{"links": map[string]any{"self": "/v1/business-metrics/bm_1/values", "next": "/v1/business-metrics/bm_1/values?page=2"},
			"data": []map[string]any{{"date": "2026-11-01", "amount": "42.00000000"}}}
	}},
	"GET /v1/providers/{id}/collection-status": {[]costfluent.Capability{costfluent.CapabilityViewProviders}, http.StatusOK, func(ids []string, _ map[string]any) any {
		return map[string]any{"providerId": ids[0], "name": "AWS", "key": "aws", "status": "active", "cadence": "daily", "period": "day",
			"isLate": false, "awaitingFirstImport": false}
	}},
	"GET /v1/savings-items/{id}": {[]costfluent.Capability{costfluent.CapabilityViewSavingsItems}, http.StatusOK, func(ids []string, _ map[string]any) any {
		return map[string]any{"id": ids[0], "title": "finding " + ids[0], "evidence": "CPU under 5% for 30 days", "estimatedMonthlySaving": "120.50000000",
			"currency": "USD", "costBasis": "onDemand", "confidence": "high", "risk": "low", "effort": "low",
			"status": "open", "source": "awsCostOptimizationHub", "createdAt": "2026-10-01T00:00:00Z"}
	}},
	"PUT /v1/savings-items/{id}/owner": {[]costfluent.Capability{costfluent.CapabilityManageSavingsItems}, http.StatusOK, func(ids []string, b map[string]any) any {
		return map[string]any{"id": ids[0], "title": "finding " + ids[0], "evidence": "CPU under 5% for 30 days", "estimatedMonthlySaving": "120.50000000",
			"currency": "USD", "costBasis": "onDemand", "owner": b["owner"], "confidence": "high", "risk": "low", "effort": "low",
			"status": "accepted", "source": "awsCostOptimizationHub", "createdAt": "2026-10-01T00:00:00Z"}
	}},
}

// serveObject answers a write, or a read of one object by ID, holding the token to the route's
// capabilities and to its own workspace as the Public API does: another workspace is 403 forbidden,
// and another organization's workspace or object is 404 not found.
func (api *fakeAPI) serveObject(w http.ResponseWriter, r *http.Request, tok token, template string, ids []string, body map[string]any) {
	route, ok := objectRoutes[r.Method+" "+template]
	if !ok {
		problem(w, http.StatusNotFound, "operation_not_found", "Resource Not Found", "no such route in the fake API: "+r.Method+" "+r.URL.Path)
		return
	}
	need := route.need
	if also, ok := alsoNeedsFor[r.Method+" "+template]; ok {
		need = append(slices.Clone(need), also(ids)...)
	}
	for _, need := range need {
		if !slices.Contains(tok.capabilities, need) {
			problem(w, http.StatusForbidden, "forbidden", "Authentication Error", "API token lacks capability: "+string(need))
			return
		}
	}
	ws := r.URL.Query().Get("workspaceId")
	if named, ok := body["workspaceId"].(string); ok && ws == "" {
		ws = named
	}
	if ws == foreignWS {
		problem(w, http.StatusNotFound, "not_found", "Not Found", "The workspace was not found")
		return
	}
	if tok.workspace != "" && ws != "" && ws != tok.workspace {
		problem(w, http.StatusForbidden, "forbidden", "Authentication Error", "Workspace token cannot access other workspaces")
		return
	}
	for _, id := range ids {
		owner, known := objects[id]
		if !known {
			problem(w, http.StatusNotFound, "not_found", "Not Found", "The object "+id+" was not found")
			return
		}
		if tok.workspace != "" && owner != tok.workspace {
			problem(w, http.StatusForbidden, "forbidden", "Authentication Error", "Workspace token cannot access other workspaces")
			return
		}
	}
	if r.Method != http.MethodGet && slices.Contains(ids, markedFiring) {
		problem(w, http.StatusConflict, "conflict", "Conflict", "This firing is already marked expected.")
		return
	}
	if r.Method == http.MethodPost && slices.Contains(ids, busySubscription) {
		w.Header().Set("Retry-After", "1800")
		problem(w, http.StatusTooManyRequests, "rate_limited", "Too Many Requests", "This organization has sent and resent 10 reports this hour.")
		return
	}
	if r.Method == http.MethodPost && slices.Contains(ids, fullMetric) {
		problem(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Payload Too Large", "An import takes at most 10,000 values.")
		return
	}
	if r.Method != http.MethodGet && slices.Contains(ids, closedFinding) {
		problem(w, http.StatusConflict, "conflict", "Conflict", "The finding is closed, so its status and owner cannot change")
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("ETag", objectETag)
	}
	if route.answer == nil {
		w.WriteHeader(route.status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(route.status)
	_ = json.NewEncoder(w).Encode(route.answer(ids, body))
}

// received is every request the fake API received, in order.
func (api *fakeAPI) received() []exchange {
	api.mu.Lock()
	defer api.mu.Unlock()
	return slices.Clone(api.exchanges)
}

// changeComponents are the changes of each dimension's components in the fake API, largest first:
// one account holds the whole change, ten services share it evenly, and the resources and owners
// sit between, so the share the top three hold ranks account, resource, owner, service.
var changeComponents = map[string][]int{
	"service":  {10, 10, 10, 10, 10, 10, 10, 10, 10, 10},
	"resource": {40, 20, 10, 10, 10, 10},
	"account":  {100},
	"owner":    {30, 20, 10, 10, 10, 10, 10},
}

// fakeCostChange is GET /v1/costs/change for the dimension and topN q names: the ranked components
// and the residual of the rest, which add up to the change of 100.
func fakeCostChange(ws string, q url.Values) map[string]any {
	dimension := cmp.Or(q.Get("dimension"), "service")
	all := changeComponents[dimension]
	top := 10
	if n, err := strconv.Atoi(q.Get("topN")); err == nil {
		top = n
	}
	top = min(top, len(all))
	components := []map[string]any{}
	residual := 0
	for i, change := range all {
		if i >= top {
			residual += change
			continue
		}
		components = append(components, map[string]any{"value": fmt.Sprintf("%s %d in %s", dimension, i+1, ws), "kind": "increased",
			"currentCost": fmt.Sprintf("%d.00000000", 100+change), "previousCost": "100.00000000", "change": fmt.Sprintf("%d.00000000", change)})
	}
	return map[string]any{"workspaceId": ws, "dimension": dimension, "month": q.Get("month"), "currentStart": q.Get("month") + "-01",
		"currentEndExclusive": "2026-12-01", "previousStart": "2026-10-01", "previousEndExclusive": "2026-11-01", "costBasis": "ActualCost",
		"currencies": []map[string]any{{"billingCurrency": "USD", "currentTotal": "1100.00000000", "previousTotal": "1000.00000000",
			"totalChange": "100.00000000", "residual": fmt.Sprintf("%d.00000000", residual), "residualComponentCount": len(all) - top,
			"components": components}}}
}
