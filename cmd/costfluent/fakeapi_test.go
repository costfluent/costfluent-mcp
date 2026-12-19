package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
)

const (
	ownWS       = "ws_own"
	reportID    = "rpt_monthly"
	tokenSecret = "cfk_ws_cli-s3cr3t-never-printed"
)

// token is what the fake API knows about one API token, as GET /v1/me reports it.
type token struct {
	name         string
	org          bool // an organization token, which names no workspace of its own
	capabilities []costfluent.Capability
	// agentWrites is its organization's setting letting AI agents write: GET /v1/me reports it, and
	// a marked write while it is off is refused with 403 agent_writes_disabled, as the Public API does.
	agentWrites bool
}

// fakeAPI answers GET /v1/me and the reads each tool makes, refusing an unknown token with 401 and
// a missing capability with 403 in the ApiError shape, as the Public API does. It is the server
// package's fake reduced to what a command needs, which a test file there cannot export.
type fakeAPI struct {
	tokens map[string]token

	mu       sync.Mutex
	requests []*http.Request

	// override answers every request but /v1/me when it returns true.
	override func(http.ResponseWriter, *http.Request) bool
}

func newFakeAPI(t *testing.T, tokens map[string]token) (*fakeAPI, *httptest.Server) {
	api := &fakeAPI{tokens: tokens}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	return api, srv
}

func problem(w http.ResponseWriter, status int, body map[string]any) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	body["status"] = status
	_ = json.NewEncoder(w).Encode(body)
}

func reply(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

// routes are the reads the tools make: the capability each needs and its answer. Amounts carry more
// digits than a float64 keeps, and names carry control characters, as customer-written names can.
type route struct {
	need   costfluent.Capability
	body   string
	status int // 200 when zero
}

var routes = map[string]route{
	"/v1/costs/summary": {costfluent.CapabilityViewCosts,
		`{"startDate":"2026-10-01","endDate":"2026-10-31","totalCost":"1234.50000000","currency":"USD"}`, 0},
	"/v1/cost-filters/translate": {costfluent.CapabilityViewCosts,
		`{"filter":"{}","query":"costs.provider = 'aws'"}`, 0},
	"/v1/allocation/rules": {costfluent.CapabilityViewCostAllocation,
		`{"links":{"self":"/v1/allocation/rules"},"data":[{"id":"alr_1","name":"Platform","priority":1,"segmentId":"seg_1","isEnabled":true}]}`, 0},
	"/v1/allocation/lookups": {costfluent.CapabilityViewCostAllocation,
		`{"links":{"self":"/v1/allocation/lookups"},"data":[{"id":"alk_1","name":"Account owners","keyField":"SubAccount","columns":[{"name":"team","defaultValue":"unowned"}],"entryCount":1}]}`, 0},
	"/v1/allocation/lookups/alk_1": {costfluent.CapabilityViewCostAllocation,
		`{"id":"alk_1","name":"Account owners","keyField":"SubAccount","columns":[{"name":"team","defaultValue":"unowned"}],"entryCount":1,"entries":[{"key":"123456789012","values":["search"],"validFrom":"2026-03-01"}]}`, 0},
	"/v1/allocation/coverage": {costfluent.CapabilityViewCostAllocation,
		`{"startDate":"2026-10-01","endDate":"2026-10-31","costBasis":"ActualCost","currencies":[]}`, 0},
	"/v1/providers/collection-status": {costfluent.CapabilityViewProviders,
		`{"links":{"self":"/v1/providers/collection-status"},"data":[{"providerId":"prv_1","name":"AWS production","key":"aws","status":"active","cadence":"daily","period":"day","isLate":false,"awaitingFirstImport":false}]}`, 0},
	"/v1/business-metrics/bm_1/values": {costfluent.CapabilityViewCostReports,
		`{"links":{"self":"/v1/business-metrics/bm_1/values"},"data":[{"date":"2026-11-01","amount":"42.00000000"}]}`, 0},
	"/v1/entitlement": {costfluent.CapabilityViewOrganization,
		`{"planCode":"growth","planName":"Growth","status":"active","currency":"USD"}`, 0},
	"/v1/usage": {costfluent.CapabilityViewOrganization,
		`{"periodStart":"2026-11-01","currency":"USD","trackedSpend":"1200.00000000"}`, 0},
	"/v1/costs/forecast": {costfluent.CapabilityViewCosts,
		`{"isAvailable":true,"currentMonthActual":"100.00000000","currentMonthForecast":"150.00000000","method":"linear","currency":"USD","forecast":[],"unconverted":[]}`, 0},
	"/v1/cost-report-subscriptions/sub_1/runs/run_1": {costfluent.CapabilityViewCostReportSubscriptions, `{"appKey":"email","language":"en","subject":"Monthly cost: 1,204.50 USD","figures":{"period":"November 2026","total":"1,204.50 USD","change":"+4.2%","dataThrough":"2026-11-30"},"rows":[{"kind":"summary","title":null,"text":"Total 1,204.50 USD"}],"linkOnly":false}`, 0},
	"/v1/cost-report-subscriptions/sub_1/runs": {costfluent.CapabilityViewCostReportSubscriptions,
		`{"links":{"self":"/v1/cost-report-subscriptions/sub_1/runs"},"data":[{"id":"run_1","at":"2026-12-08T08:00:00Z","requested":false,"destinations":[{"appId":"app_slack","status":"failed","attempts":5,"maxAttempts":5,"createdAt":"2026-12-08T08:00:00Z"}]}]}`, 0},
	"/v1/cost-alerts/cal_1/events": {costfluent.CapabilityViewCosts,
		`{"links":{"self":"/v1/cost-alerts/cal_1/events"},"data":[{"id":"alrt_evt_1","status":"triggered","triggeredAt":"2026-11-20T07:30:00Z","thresholdValue":"100.00000000","actualValue":"150.00000000"}]}`, 0},
	"/v1/teams": {costfluent.CapabilityViewMembers,
		`{"links":{"self":"/v1/teams"},"data":[{"id":"team_everyone","name":"Everyone","visibility":"organization","isSystemTeam":true,"memberCount":12,"createdAt":"2026-01-01T00:00:00Z"}]}`, 0},
	"/v1/apps": {costfluent.CapabilityViewMembers,
		`{"links":{"self":"/v1/apps"},"data":[{"id":"app_slack","key":"slack","name":"#finops","config":{"webhookUrl":"***"},"isEnabled":true,"createdAt":"2026-01-01T00:00:00Z"}]}`, 0},
	"/v1/tag-keys": {costfluent.CapabilityViewOrganization,
		`{"links":{"self":"/v1/tag-keys"},"data":[{"id":"tk_1","key":"team","providerKeys":["team"],"createdAt":"2026-01-01T00:00:00Z","isHidden":false,"isPreferred":true}]}`, 0},
	"/v1/cost-estimates": {costfluent.CapabilityViewCosts,
		`{"links":{"self":"/v1/cost-estimates"},"data":[{"id":"cest_1","workspaceId":"ws_own","repository":"shop/infra","source":"infracost","currency":"USD","state":"proposed","resourceCount":1,"createdAt":"2026-11-01T00:00:00Z","planned":{"monthlyCostBefore":"100.00000000","monthlyCostAfter":"130.00000000","monthlyChange":"30.00000000","unpricedResources":0}}]}`, 0},
	"/v1/costs/change": {costfluent.CapabilityViewCosts,
		`{"workspaceId":"ws_own","dimension":"account","month":"2026-11","currentStart":"2026-11-01","currentEndExclusive":"2026-12-01","previousStart":"2026-10-01","previousEndExclusive":"2026-11-01","costBasis":"ActualCost","currencies":[{"billingCurrency":"USD","currentTotal":"1100.00000000","previousTotal":"1000.00000000","totalChange":"100.00000000","residual":"0.00000000","residualComponentCount":0,"components":[{"value":"111122223333","kind":"increased","currentCost":"1100.00000000","previousCost":"1000.00000000","change":"100.00000000"}]}]}`, 0},
	"/v1/costs/change/movers": {costfluent.CapabilityViewCosts,
		`{"currentStart":"2026-10-22","currentEnd":"2026-11-20","previousStart":"2026-09-22","previousEnd":"2026-10-21","currency":"USD","services":[{"value":"AmazonEC2","currentCost":"150.00000000","previousCost":"100.00000000","change":"50.00000000","changePercent":50}],"accounts":[],"unconverted":[]}`, 0},
	"/v1/costs/dimensions": {costfluent.CapabilityViewCosts,
		`{"workspaceId":"ws_own","dimension":"ServiceName","currency":"USD","hasMore":false,"values":[{"value":"AmazonEC2","cost":"12.00000000"}]}`, 0},
	"/v1/costs/change-tree": {costfluent.CapabilityViewCosts,
		`{"workspaceId":"ws_own","currentStart":"2026-10-01","currentEnd":"2026-10-31","previousStart":"2026-09-01","previousEnd":"2026-09-30","currency":"USD","unconverted":[],"truncated":false,"nodes":[{"direction":"increase","depth":1,"cost":"150.00000000","previousCost":"100.00000000","change":"50.00000000","path":[{"dimension":"ServiceName","value":"AmazonEC2"}]}]}`, 0},
	"/v1/dashboards/dsh_1/widgets/wdg_1/data": {costfluent.CapabilityViewDashboards, `{"summary":{"totalCost":"99.00000000","currency":"USD","measure":"cost"},"series":[],"breakdown":[{"keys":["Amazon EC2"],"cost":"99.00000000","percent":100}]}`, 0},
	"/v1/workspaces/" + ownWS: {costfluent.CapabilityViewWorkspace,
		`{"id":"ws_own","name":"Prod","currency":"USD","timeZone":"UTC","createdAt":"2026-01-01T00:00:00Z"}`, 0},
	"/v1/workspaces/" + ownWS + "/tag-policy": {costfluent.CapabilityViewTags,
		`{"rules":[{"accountIds":[],"requiredKeys":["team"]}]}`, 0},
	"/v1/workspace-providers": {costfluent.CapabilityViewWorkspace,
		`{"links":{"self":"/v1/workspace-providers"},"data":[{"id":"wsp_1","workspaceId":"ws_own","providerId":"prv_1","providerName":"AWS production","providerKey":"aws"}]}`, 0},
	"/v1/providers": {costfluent.CapabilityViewProviders,
		`{"links":{"self":"/v1/providers"},"data":[{"id":"prv_1","key":"aws","displayName":"AWS production","status":"active","lastSyncAt":"2026-11-20T06:00:00Z","lastSyncStatus":"succeeded","isSample":false}]}`, 0},
	"/v1/dashboards": {costfluent.CapabilityViewDashboards,
		`{"links":{"self":"/v1/dashboards"},"data":[{"id":"dsh_1","title":"Platform","isDefault":false,"dateInterval":"last30Days","dateBin":"day","widgets":[],"createdAt":"2026-11-02T08:00:00Z"}]}`, 0},
	"/v1/segments": {costfluent.CapabilityViewCostAllocation,
		`{"links":{"self":"/v1/segments"},"data":[{"id":"seg_1","teamLabel":"platform","product":"shop","costCentre":"cc-1","label":"Platform","isShared":false,"createdAt":"2026-01-01T00:00:00Z"}]}`, 0},
	"/v1/cost-alerts": {costfluent.CapabilityViewCosts,
		`{"links":{"self":"/v1/cost-alerts"},"data":[{"id":"cal_1","name":"EC2","thresholdType":"absolute","thresholdValue":"1000.00000000","appIds":[],"evaluationFrequencyMinutes":60,"status":"active","createdAt":"2026-11-02T08:00:00Z"}]}`, 0},
	"/v1/business-metrics": {costfluent.CapabilityViewCostReports,
		`{"links":{"self":"/v1/business-metrics"},"data":[{"id":"bm_1","name":"Orders","unit":"order","labelColumns":[]}]}`, 0},
	"/v1/saved-filters": {costfluent.CapabilityViewCostReports,
		`{"links":{"self":"/v1/saved-filters"},"data":[{"id":"sf_1","title":"EC2 only","filter":"{}","isDefault":false,"createdAt":"2026-01-01T00:00:00Z"}]}`, 0},
	"/v1/folders": {costfluent.CapabilityViewCostReports,
		`{"links":{"self":"/v1/folders"},"data":[{"id":"fld_1","title":"Monthly reviews"}]}`, 0},
	"/v1/virtual-tags": {costfluent.CapabilityViewTags,
		`{"links":{"self":"/v1/virtual-tags"},"data":[{"id":"vt_1","key":"team"}]}`, 0},
	"/v1/cost-report-subscriptions": {costfluent.CapabilityViewCostReportSubscriptions,
		`{"links":{"self":"/v1/cost-report-subscriptions"},"data":[{"id":"sub_1","costReportId":"rpt_monthly","name":"Monthly to finance"}]}`, 0},
	"/v1/workspaces": {costfluent.CapabilityViewWorkspace,
		`{"links":{"self":"/v1/workspaces"},"data":[{"id":"ws_own","name":"Prod\u001b[31m","currency":"USD","timeZone":"UTC","createdAt":"2026-01-01T00:00:00Z"}]}`, 0},
	"/v1/costs": {costfluent.CapabilityViewCosts,
		`{"links":{"self":"/v1/costs","next":"/v1/costs?page=2"},"data":[{"date":"2026-10-01","cost":"12345678901234.12345678","currency":"USD","dimensions":{"ServiceName":"AmazonEC2"}}],"meta":{"startDate":"2026-10-01","endDate":"2026-10-31","granularity":"day","totalRecords":2,"totalCost":"25.00000000","currency":"USD"}}`, 0},
	"/v1/cost-reports": {costfluent.CapabilityViewCostReports,
		`{"links":{"self":"/v1/cost-reports"},"data":[{"id":"rpt_monthly","title":"Monthly","chartType":"bar","dateBin":"day","dateInterval":"thisMonth","groupBy":[],"settings":{},"isDefault":true}]}`, 0},
	"/v1/cost-reports/" + reportID + "/data": {costfluent.CapabilityViewCosts,
		`{"summary":{"totalCost":"99.00000000","currency":"USD","measure":"cost"},"series":[],"breakdown":[{"keys":["ws_own"],"cost":"99.00000000","percent":100}]}`, 0},
	"/v1/cost-reports/" + reportID + "/sql": {costfluent.CapabilityViewCosts,
		`{"dialect":"athena","sql":"SELECT 1 FROM focus_costs","unsupported":[]}`, 0},
	"/v1/cost-reports/" + reportID + "/month-snapshots": {costfluent.CapabilityViewCosts,
		`{"links":{"self":"/v1/cost-reports/` + reportID + `/month-snapshots"},"data":[{"month":"2026-11","recordedAt":"2026-12-16T00:50:00Z","total":"1000.00000000","currency":"USD"}]}`, 0},
	"/v1/annotations": {costfluent.CapabilityViewCostReports,
		`{"links":{"self":"/v1/annotations"},"data":[{"id":"ann_note","date":"2026-10-20","source":"manual","text":"deploy","costReportIds":["rpt_monthly"],"createdAt":"2026-10-21T08:00:00Z"}]}`, 0},
	"/v1/change-events": {costfluent.CapabilityViewCostReports,
		`{"links":{"self":"/v1/change-events"},"data":[{"kind":"deployment","subject":"acme/shop","label":"production","url":"https://github.com/acme/shop/deployments","occurredAt":"2026-10-20T14:30:00Z"}]}`, 0},
	"/v1/events": {costfluent.CapabilityViewWorkspace,
		`{"links":{"self":"/v1/events"},"data":[{"id":"evt_1","type":"budget_alert","occurredAt":"2026-11-20T12:00:00Z","workspaceId":"ws_own","data":{"budget_id":"bud_1"}}]}`, 0},
	"/v1/budgets": {costfluent.CapabilityViewBudgets,
		`{"links":{"self":"/v1/budgets"},"data":[{"id":"bud_1","name":"Production","amount":"100.00000000","currency":"USD","startDate":"2026-01-01","intervalCount":1,"intervalUnit":"month","status":"active","state":"onTrack","currentSpend":"40.00000000"}]}`, 0},
	"/v1/budgets/bud_1/grid": {costfluent.CapabilityViewBudgets,
		`{"budgetId":"bud_1","name":"Production","currency":"USD","periods":[{"startDate":"2026-10-01","endDate":"2026-10-31"}],"rows":[{"kind":"total","cells":[{"budget":"100.00000000","actual":"40.00000000"}]},{"kind":"line","value":"Amazon EC2","cells":[{"budget":"40.00000000"}]}]}`, 0},
	"/v1/anomalies": {costfluent.CapabilityViewAnomalies,
		`{"links":{"self":"/v1/anomalies"},"data":[{"id":"anm_1","workspaceId":"ws_own","providerId":"prv_1","anomalyDate":"2026-10-10","serviceName":"AmazonEC2","anomalyType":"spike","severity":"high","expectedCost":"10.00000000","actualCost":"30.00000000","deviationPercent":200,"currency":"USD","status":"open"}]}`, 0},
	"/v1/savings-items": {costfluent.CapabilityViewSavingsItems,
		`{"links":{"self":"/v1/savings-items"},"data":[{"id":"sav_1","title":"Idle volume","estimatedMonthlySaving":"120.50000000","currency":"USD","confidence":"high","risk":"low","effort":"low","status":"open","source":"curated","kind":"idle","createdAt":"2026-10-01T00:00:00Z"}]}`, 0},
	"/v1/commitments": {costfluent.CapabilityViewCosts,
		`{"links":{"self":"/v1/commitments"},"data":[{"id":"ri-0abc","providerId":"prv_1","provider":"aws","type":"ReservedInstance","status":"active","termYears":1,"currency":"USD"}]}`, 0},
	"/v1/commitments/coverage": {costfluent.CapabilityViewCosts,
		`{"currency":"USD","granularity":"month","data":[],"totals":[{"provider":"aws","coveragePercent":80}]}`, 0},
	"/v1/kubernetes/efficiency": {costfluent.CapabilityViewCosts,
		`{"currency":"USD","level":"cluster","truncated":false,"unconverted":[],"rows":[{"cluster":"prod","cost":"300.00000000","idleCost":"75.00000000"}]}`, 0},
	"/v1/bigquery/jobs": {costfluent.CapabilityViewCosts,
		`{"currency":"USD","rows":[{"jobs":1,"cost":"60.00000000","jobsWithoutCost":0,"slotHours":3,"tebibytesBilled":6,"computeIntensity":0.5,"durationMs":4200,"job":{"project":"shop","location":"EU","jobId":"job_1","createdAt":"2026-10-19T12:00:00Z","statementType":"SELECT","onReservation":false,"cacheHit":false,"labels":{"node_id":"orders"}}}],"truncated":false,"total":{"jobs":1,"cost":"60.00000000","jobsWithoutCost":0},"failedOrStopped":{"jobs":0,"jobsWithoutCost":0},"unmatchedCost":"0.00000000","unconverted":[],"projects":[{"project":"shop","location":"EU","outcome":"collected","collectedAt":"2026-10-20T03:00:00Z"}]}`, 0},
	"/v1/bigquery/jobs/job_1": {costfluent.CapabilityViewCosts,
		`{"currency":"USD","job":{"jobs":1,"cost":"60.00000000","jobsWithoutCost":0,"slotHours":3,"tebibytesBilled":6,"computeIntensity":0.5,"durationMs":4200,"job":{"project":"shop","location":"EU","jobId":"job_1","createdAt":"2026-10-19T12:00:00Z","statementType":"SELECT","onReservation":false,"cacheHit":false,"labels":{"node_id":"orders"}}},"live":{"outcome":"read","statement":"SELECT total FROM shop.orders","tables":[],"readsOtherTables":false,"stages":[]}}`, 0},
}

func (api *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	api.mu.Lock()
	api.requests = append(api.requests, r)
	api.mu.Unlock()

	secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	tok, known := api.tokens[secret]
	if !ok || !known {
		problem(w, http.StatusUnauthorized, map[string]any{"code": "unauthorized", "title": "Authentication Error",
			"detail": "The API token is invalid or expired", "retryable": false, "traceId": "trace-401"})
		return
	}
	if r.URL.Path == "/v1/me" {
		me := map[string]any{"organizationId": "org_1", "workspaceId": ownWS, "tokenType": "workspace",
			"tokenName": tok.name, "capabilities": tok.capabilities, "agentWritesAllowed": tok.agentWrites}
		if tok.org {
			me["workspaceId"], me["tokenType"] = nil, "organization"
		}
		body, _ := json.Marshal(me)
		reply(w, string(body))
		return
	}
	if api.override != nil && api.override(w, r) {
		return
	}
	if _, marked := r.Header[http.CanonicalHeaderKey(costfluent.AgentHeader)]; marked && !tok.agentWrites && r.Method != http.MethodGet &&
		!slices.Contains(previews, r.URL.Path) { // a preview reads and stores nothing, so the API answers it
		problem(w, http.StatusForbidden, map[string]any{"code": "agent_writes_disabled", "title": "Forbidden",
			"detail": "This organization does not let AI agents create and change objects", "retryable": false, "traceId": "trace-403"})
		return
	}
	route, ok := routes[r.URL.Path]
	if write, isWrite := writeRoutes[r.Method+" "+r.URL.Path]; isWrite {
		route, ok = write, true
	} else if r.Method != http.MethodGet {
		ok = false
	}
	if !ok {
		// The Public API's answer to a path no operation serves; not_found would read as a missing object.
		problem(w, http.StatusNotFound, map[string]any{"type": "about:blank", "title": "Resource Not Found",
			"code": "operation_not_found", "detail": "no such route: " + r.URL.Path, "retryable": false, "traceId": "trace-404"})
		return
	}
	if !slices.Contains(tok.capabilities, route.need) {
		problem(w, http.StatusForbidden, map[string]any{"code": "forbidden", "detail": "API token lacks capability: " + string(route.need)})
		return
	}
	if route.status != 0 {
		if route.body != "" {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(route.status)
		_, _ = w.Write([]byte(route.body))
		return
	}
	reply(w, route.body)
}

// previews are the POSTs the API marks read-only and answers with agent writes off.
var previews = []string{"/v1/allocation/trace", "/v1/cost-report-subscriptions/preview", "/v1/cost-reports/preview", "/v1/allocation/rules/preview", "/v1/virtual-tags/preview", "/v1/cost-alerts/preview"}

// writeRoutes are the writes the write tools make and the reads by ID around them, by method and path.
var writeRoutes = map[string]route{
	"POST /v1/annotations": {costfluent.CapabilityUpdateCostReport,
		`{"id":"ann_new","date":"2026-11-02","source":"manual","text":"deploy","costReportIds":["rpt_monthly"],"createdAt":"2026-11-02T08:00:00Z"}`, http.StatusCreated},
	"POST /v1/cost-reports":                      {costfluent.CapabilityCreateCostReport, `{"id":"rpt_new","title":"EC2"}`, http.StatusCreated},
	"POST /v1/cost-alerts/preview":               {costfluent.CapabilityViewCosts, `{"currency":"USD","startDate":"2026-10-26","endDate":"2026-12-09","firingDays":2,"notifications":1,"days":[{"date":"2026-12-08","actual":"150.00000000","breached":true,"notifies":true,"suppressed":false}],"groupsLeftOut":false}`, 0},
	"POST /v1/cost-report-subscriptions/preview": {costfluent.CapabilityViewCostReportSubscriptions, `{"appKey":"slack","language":"en","subject":"Monthly cost: 1,310.00 USD","figures":{"period":"November 2026","total":"1,310.00 USD","change":"+4.2%","dataThrough":"2026-11-30"},"rows":[{"kind":"summary","title":null,"text":"Total 1,310.00 USD"}],"linkOnly":false}`, 0},
	"POST /v1/allocation/trace":                  {costfluent.CapabilityViewCostAllocation, `{"virtualTags":[{"virtualTagId":"vt_1","key":"environment","value":"production","source":"collapsedKey","tagKey":"env","valueMapped":true}],"allocation":{"ruleId":"alr_1","ruleName":"All compute","segmentId":"seg_1","segmentName":"Compute","segmentShared":false}}`, 0},
	"POST /v1/allocation/rules/preview":          {costfluent.CapabilityViewCostAllocation, `[{"billingCurrency":"USD","movedCost":"120.00000000","movedRecordCount":42,"coverageBefore":0.5,"coverageAfter":0.62,"matchedCost":"150.00000000","claimedEarlier":[],"segmentChanges":[]}]`, 0},
	"POST /v1/virtual-tags/preview":              {costfluent.CapabilityManageTags, `{"totalCost":"200.00000000","currency":"USD","startDate":"2026-11-10","endDate":"2026-12-09","values":[{"key":"platform","cost":"150.00000000"}],"rules":[]}`, 0},
	"POST /v1/cost-reports/preview":              {costfluent.CapabilityViewCosts, `{"summary":{"totalCost":"99.00000000","currency":"USD","measure":"cost"},"series":[],"breakdown":[{"keys":["Amazon EC2"],"cost":"99.00000000","percent":100}]}`, 0},
	"GET /v1/cost-reports/rpt_new": {costfluent.CapabilityViewCostReports,
		`{"id":"rpt_new","title":"EC2","chartType":"bar","dateBin":"day","dateInterval":"thisMonth","groupBy":[],"settings":{}}`, 0},
	"PUT /v1/cost-reports/rpt_monthly": {costfluent.CapabilityUpdateCostReport,
		`{"id":"rpt_monthly","title":"Renamed","chartType":"bar","dateBin":"day","dateInterval":"thisMonth","groupBy":[],"settings":{}}`, 0},
	"POST /v1/budgets": {costfluent.CapabilityCreateBudget,
		`{"id":"bud_new","name":"Platform","amount":"5000.00000000","currency":"USD","startDate":"2026-11-01","intervalCount":1,"intervalUnit":"month","status":"active","state":"onTrack"}`, http.StatusCreated},
	"PUT /v1/budgets/bud_1": {costfluent.CapabilityUpdateBudget,
		`{"id":"bud_1","name":"Renamed","amount":"100.00000000","currency":"USD","startDate":"2026-01-01","intervalCount":1,"intervalUnit":"month","status":"active","state":"onTrack"}`, 0},
	"POST /v1/cost-alerts": {costfluent.CapabilityManageAlerts, `{"id":"cal_new","name":"EC2"}`, http.StatusCreated},
	"GET /v1/cost-alerts/cal_new": {costfluent.CapabilityViewCosts,
		`{"id":"cal_new","name":"EC2","thresholdType":"absolute","thresholdValue":"1000.00000000","appIds":[],"evaluationFrequencyMinutes":60,"status":"active","createdAt":"2026-11-02T08:00:00Z"}`, 0},
	"PUT /v1/cost-alerts/cal_1": {costfluent.CapabilityManageAlerts,
		`{"id":"cal_1","name":"EC2","thresholdType":"absolute","thresholdValue":"2000.00000000","appIds":[],"evaluationFrequencyMinutes":60,"status":"active","createdAt":"2026-11-02T08:00:00Z"}`, 0},
	"POST /v1/cost-alerts/cal_1/pause": {costfluent.CapabilityManageAlerts, "", http.StatusNoContent},
	"POST /v1/cost-alerts/cal_1/archive": {costfluent.CapabilityManageAlerts,
		`{"id":"cal_1","name":"EC2","thresholdType":"absolute","thresholdValue":"1000.00000000","appIds":[],"evaluationFrequencyMinutes":60,"status":"active","createdAt":"2026-11-02T08:00:00Z","archivedAt":"2026-12-01T10:00:00Z"}`, 0},
	"POST /v1/cost-alerts/cal_1/restore":   {costfluent.CapabilityManageAlerts, `{"id":"cal_1","name":"EC2","thresholdType":"absolute","thresholdValue":"1000.00000000","appIds":[],"evaluationFrequencyMinutes":60,"status":"active","createdAt":"2026-11-02T08:00:00Z"}`, 0},
	"POST /v1/cost-alerts/cal_1/duplicate": {costfluent.CapabilityManageAlerts, `{"id":"cal_copy","name":"Copy of EC2"}`, http.StatusCreated},
	"GET /v1/cost-alerts/cal_copy": {costfluent.CapabilityViewCosts,
		`{"id":"cal_copy","name":"Copy of EC2","thresholdType":"absolute","thresholdValue":"1000.00000000","appIds":[],"evaluationFrequencyMinutes":60,"status":"paused","createdAt":"2026-12-01T10:00:00Z"}`, 0},
	"POST /v1/cost-alerts/cal_1/test":   {costfluent.CapabilityManageAlerts, "", http.StatusNoContent},
	"POST /v1/cost-alerts/cal_1/resume": {costfluent.CapabilityManageAlerts, "", http.StatusNoContent},
	"POST /v1/cost-alerts/cal_1/events/alrt_evt_1/mark-expected": {costfluent.CapabilityManageAlerts,
		`{"event":{"id":"alrt_evt_1","triggeredAt":"2026-11-20T07:30:00Z","thresholdValue":"100.00000000","actualValue":"150.00000000","status":"acknowledged"},"reports":[{"id":"rpt_monthly","title":"Monthly"}]}`, 0},
	"POST /v1/segments": {costfluent.CapabilityManageCostAllocation,
		`{"id":"seg_new","teamLabel":"platform","product":"shop","costCentre":"cc-1","isShared":false}`, http.StatusCreated},
	"PUT /v1/segments/seg_1": {costfluent.CapabilityManageCostAllocation,
		`{"id":"seg_1","teamLabel":"platform","product":"checkout","costCentre":"cc-1","isShared":false}`, 0},
	"POST /v1/allocation/rules": {costfluent.CapabilityManageCostAllocation,
		`{"id":"alr_new","name":"EKS","priority":100,"filter":"[]","costKind":"direct","segmentId":"seg_1","isEnabled":false,"createdAt":"2026-12-09T08:00:00Z"}`, http.StatusCreated},
	"PUT /v1/allocation/rules/alr_1": {costfluent.CapabilityManageCostAllocation,
		`{"id":"alr_1","name":"EKS","priority":5,"filter":"[]","costKind":"direct","segmentId":"seg_1","isEnabled":true,"createdAt":"2026-12-09T08:00:00Z"}`, 0},
	"POST /v1/allocation/rules/order": {costfluent.CapabilityManageCostAllocation,
		`[{"id":"alr_1","name":"EKS","priority":10,"filter":"[]","costKind":"direct","segmentId":"seg_1","isEnabled":true,"createdAt":"2026-12-09T08:00:00Z"}]`, 0},
	"POST /v1/virtual-tags": {costfluent.CapabilityManageTags, `{"id":"vt_new","key":"team"}`, http.StatusCreated},
	"GET /v1/virtual-tags/vt_new": {costfluent.CapabilityViewTags,
		`{"id":"vt_new","key":"team","collapsedTagKeys":["team"],"rules":[],"valueMap":[]}`, 0},
	"PATCH /v1/virtual-tags/vt_1": {costfluent.CapabilityManageTags,
		`{"id":"vt_1","key":"team","defaultValue":"untagged","collapsedTagKeys":[],"rules":[],"valueMap":[]}`, 0},
	"POST /v1/cost-report-subscriptions": {costfluent.CapabilityManageCostReportSubscriptions, `{"id":"sub_new"}`, http.StatusCreated},
	"GET /v1/cost-report-subscriptions/sub_new": {costfluent.CapabilityViewCostReportSubscriptions,
		`{"id":"sub_new","costReportId":"rpt_monthly","name":"Weekly","scheduleType":"weekly","deliveryHour":8,"timeZone":"Europe/Berlin","appIds":["app_slack"],"isActive":true,"createdAt":"2026-12-10T08:00:00Z"}`, 0},
	"PATCH /v1/cost-report-subscriptions/sub_1": {costfluent.CapabilityManageCostReportSubscriptions,
		`{"id":"sub_1","costReportId":"rpt_monthly","name":"Weekly","scheduleType":"weekly","deliveryHour":9,"timeZone":"Europe/Berlin","appIds":["app_slack"],"isActive":true,"createdAt":"2026-10-01T08:00:00Z"}`, 0},
	"POST /v1/cost-report-subscriptions/sub_1/send":              {costfluent.CapabilityManageCostReportSubscriptions, `{"id":"sub_1","costReportId":"rpt_monthly","name":"Monthly to finance","scheduleType":"onDemand","appIds":["app_slack"],"isActive":true,"createdAt":"2026-10-01T00:00:00Z","sendRequestedAt":"2026-12-10T09:00:00Z"}`, http.StatusOK},
	"POST /v1/cost-report-subscriptions/sub_1/runs/run_1/resend": {costfluent.CapabilityManageCostReportSubscriptions, `{"resent":1,"added":0}`, http.StatusOK},
	"POST /v1/cost-report-subscriptions/sub_1/activate":          {costfluent.CapabilityManageCostReportSubscriptions, "", http.StatusNoContent},
	"POST /v1/cost-report-subscriptions/sub_1/deactivate":        {costfluent.CapabilityManageCostReportSubscriptions, "", http.StatusNoContent},
	"PUT /v1/dashboards/dsh_1":                                   {costfluent.CapabilityUpdateDashboard, `{"id":"dsh_1","title":"Renamed","isDefault":false,"dateInterval":"last30Days","dateBin":"day","widgets":[],"createdAt":"2026-11-02T08:00:00Z"}`, 0},
	"PUT /v1/dashboards/dsh_1/default":                           {costfluent.CapabilityUpdateDashboard, `{"id":"dsh_1","title":"Platform","isDefault":true,"dateInterval":"last30Days","dateBin":"day","widgets":[],"createdAt":"2026-11-02T08:00:00Z"}`, 0},
	"PUT /v1/teams/team_1/workspaces/ws_own/default-dashboard":   {costfluent.CapabilityManageWorkspaceAccess, `{"workspaceId":"ws_own","workspaceName":"Own","accessLevel":"canView","defaultDashboardId":"dsh_1"}`, http.StatusOK},
	"PUT /v1/dashboards/dsh_1/saved-filter":                      {costfluent.CapabilityUpdateDashboard, `{"id":"dsh_1","title":"Platform","isDefault":false,"dateInterval":"last30Days","dateBin":"day","widgets":[],"createdAt":"2026-11-02T08:00:00Z","savedFilterId":"sfl_1"}`, 0},
	"PUT /v1/dashboards/dsh_1/widgets/wdg_1": {costfluent.CapabilityUpdateDashboard,
		`{"id":"wdg_1","type":"costReport","costReportId":"rpt_monthly","display":"table","title":"Monthly","position":{"x":0,"y":0,"w":6,"h":4}}`, 0},
	"GET /v1/annotations/ann_note":          {costfluent.CapabilityViewCostReports, `{"id":"ann_note","date":"2026-10-20","source":"manual","text":"deploy","costReportIds":["rpt_monthly"],"wholeWorkspace":false,"tags":[],"context":[],"createdAt":"2026-10-20T08:00:00Z"}`, 0},
	"PUT /v1/annotations/ann_note":          {costfluent.CapabilityUpdateCostReport, `{"id":"ann_note","date":"2026-10-20","source":"manual","text":"rolled back","costReportIds":["rpt_monthly"],"wholeWorkspace":false,"tags":[],"context":[],"createdAt":"2026-10-20T08:00:00Z"}`, 0},
	"POST /v1/annotations/ann_note/resolve": {costfluent.CapabilityUpdateCostReport, `{"id":"ann_note","date":"2026-10-20","source":"manual","text":"deploy","costReportIds":["rpt_monthly"],"wholeWorkspace":false,"tags":[],"context":[],"createdAt":"2026-10-20T08:00:00Z","resolvedAt":"2026-12-10T09:00:00Z"}`, 0},
	"POST /v1/annotations/ann_note/reopen":  {costfluent.CapabilityUpdateCostReport, `{"id":"ann_note","date":"2026-10-20","source":"manual","text":"deploy","costReportIds":["rpt_monthly"],"wholeWorkspace":false,"tags":[],"context":[],"createdAt":"2026-10-20T08:00:00Z"}`, 0},
	"POST /v1/business-metrics/bm_1/values": {costfluent.CapabilityManageBusinessMetrics, `{"created":1,"updated":0,"unchanged":0}`, 0},
	"POST /v1/dashboards":                   {costfluent.CapabilityCreateDashboard, `{"id":"dsh_new","title":"Platform"}`, http.StatusCreated},
	"GET /v1/dashboards/dsh_new": {costfluent.CapabilityViewDashboards,
		`{"id":"dsh_new","title":"Platform","isDefault":false,"dateInterval":"last30Days","dateBin":"day","widgets":[],"createdAt":"2026-11-02T08:00:00Z"}`, 0},
	"GET /v1/dashboards/dsh_1": {costfluent.CapabilityViewDashboards,
		`{"id":"dsh_1","title":"Platform","isDefault":false,"dateInterval":"last30Days","dateBin":"day","widgets":[],"createdAt":"2026-11-02T08:00:00Z"}`, 0},
	"POST /v1/dashboards/dsh_1/widgets": {costfluent.CapabilityUpdateDashboard, `{"id":"wdg_new","title":"Monthly"}`, http.StatusCreated},
	"GET /v1/dashboards/dsh_1/widgets/wdg_new": {costfluent.CapabilityViewDashboards,
		`{"id":"wdg_new","type":"costReport","costReportId":"rpt_monthly","display":"chart","title":"Monthly","position":{"x":0,"y":0,"w":6,"h":4}}`, 0},
	"POST /v1/anomalies/anm_1/acknowledge": {costfluent.CapabilityAcknowledgeAnomaly, "", http.StatusNoContent},
	"POST /v1/savings-items/sav_1/reject":  {costfluent.CapabilityRespondToSavingsItem, "", http.StatusNoContent},
	"PUT /v1/savings-items/sav_1/owner": {costfluent.CapabilityManageSavingsItems,
		`{"id":"sav_1","title":"Idle volume","evidence":"unattached for 30 days","estimatedMonthlySaving":"12.00000000","currency":"USD","costBasis":"onDemand","owner":"Platform team","confidence":"high","risk":"low","effort":"low","status":"accepted","source":"operator","createdAt":"2026-10-01T00:00:00Z"}`, 0},
}

// last is the last request the fake API received for path, or nil.
func (api *fakeAPI) last(path string) *http.Request {
	api.mu.Lock()
	defer api.mu.Unlock()
	for i := len(api.requests) - 1; i >= 0; i-- {
		if api.requests[i].URL.Path == path {
			return api.requests[i]
		}
	}
	return nil
}

func (api *fakeAPI) count() int {
	api.mu.Lock()
	defer api.mu.Unlock()
	return len(api.requests)
}

func (api *fakeAPI) query(t *testing.T, path string) url.Values {
	t.Helper()
	r := api.last(path)
	if r == nil {
		t.Fatalf("the API received no request for %s", path)
	}
	return r.URL.Query()
}
