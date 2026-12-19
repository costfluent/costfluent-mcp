package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
	"github.com/costfluent/costfluent-mcp/internal/docs"
)

// pageSize is the page every list tool reads: the largest the API serves.
const pageSize = 100

// Cost rows a query_costs call returns by default and at most. The default keeps one answer
// within an assistant's context; the maximum is the API's page.
const (
	defaultCostRows = 500
	maxCostRows     = costfluent.CostDataPageSize
)

type handlers struct {
	client *costfluent.Client
	me     *costfluent.Me
	docs   *docs.Source // the process's shared one when nil
}

func (h *handlers) tools() []toolDef {
	return []toolDef{
		{"get_workspace_context", costfluent.CapabilityViewWorkspace, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name: "get_workspace_context",
				Description: tenantText("Call it first: a workspace at a glance. Its currency and time zone, the tools this token is served and whether it may write, " +
					"the measures, amounts and group_by slots the cost reads take, its connections with their last sync, saved reports, dashboards, " +
					"segments, budgets, cost alerts, business metrics and tag policy, up to 20 of each, and call_next, the tools to call next and why. " +
					"A section the token may not read is named in skipped with the capability it needs. sample_data says when every connection " +
					"is sample data. Needs viewWorkspace (“View workspaces”)."),
				Annotations: readOnly("Get workspace context"),
			}, handle(h.getWorkspaceContext))
		}, reads, ofWorkspace},
		{"search_saved_objects", costfluent.CapabilityViewCostReports, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name: "search_saved_objects",
				Description: tenantText("Find a workspace's saved objects by the words in their names: cost reports, saved filters, folders, dashboards, " +
					"budgets, segments, virtual tags, cost alerts, annotations, business metrics and report subscriptions, up to 20 of each kind, " +
					"each named with its kind and ID. A kind the token may not read is named in skipped with the capability it needs. " +
					"Needs viewCostReports (“View cost reports”)."),
				Annotations: readOnly("Search saved objects"),
			}, handle(h.searchSavedObjects))
		}, reads, ofWorkspace},
		{"list_workspaces", costfluent.CapabilityViewWorkspace, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_workspaces",
				Description: tenantText("List the workspaces this API token can read, with their currency and time zone. A workspace token sees only its own. Needs viewWorkspace (“View workspaces”)."),
				Annotations: readOnly("List workspaces"),
			}, handle(h.listWorkspaces))
		}, reads, ofWorkspace},
		{"query_costs", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "query_costs",
				Description: tenantText("Query cost, usage or resource count over a date range or a named range, per period and optionally grouped, narrowed by a Costfluent cost filter. Without workspace_id an organization token reads every workspace." + dateIntervalNames + " A named range takes no start_date or end_date. It reads page 1 only; later pages are custom with the dates its meta answers. Its meta's idleCapacitySpread says where Kubernetes idle capacity went: off keeps it as the __idle__ namespace, byCluster or byNode spread it onto the namespaces that ran there. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("Query costs"),
			}, handle(h.queryCosts))
		}, reads, ofWorkspace},
		{"list_cost_reports", costfluent.CapabilityViewCostReports, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_cost_reports",
				Description: tenantText("List a workspace's saved cost reports: their window, grouping, filter and settings. Needs viewCostReports (“View cost reports”)."),
				Annotations: readOnly("List cost reports"),
			}, handle(h.listCostReports))
		}, reads, ofWorkspace},
		{"get_cost_report_data", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_cost_report_data",
				Description: tenantText("Compute the numbers a saved cost report shows now: its total, series per period and breakdown by group. A report too large for one answer keeps only its most recent periods, at least its last: series_omitted_periods counts the dates left out and series_from is the first date its series, comparison, unit cost and forecast keep, while the summary, breakdown and names always cover the whole window; query_costs over the report's startDate to endDate with a coarser granularity reads the earlier periods. Needs viewCosts (“View costs”), and viewCostReports (“View cost reports”) too for a report that charts a business metric."),
				Annotations: readOnly("Get cost report data"),
			}, handle(h.getCostReportData))
		}, reads, ofWorkspace},
		{"get_cost_report_sql", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_cost_report_sql",
				Description: tenantText("Write a saved cost report's SQL over the bucket export's FOCUS columns for one engine, reading FROM focus_costs (replace with your table), amounts per billing currency. A setting the export cannot express, such as a segment, gets no SQL and its reason. Needs viewCosts (“View costs”), and viewCostReports (“View cost reports”) for a report charting a business metric."),
				Annotations: readOnly("Get cost report SQL"),
			}, handle(h.getCostReportSQL))
		}, reads, ofWorkspace},
		{"get_cost_report_snapshots", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_cost_report_snapshots",
				Description: tenantText("List the months a saved cost report recorded on its workspace's record day, newest first, or read one with month (yyyy-MM): its total and rows as read that day, the connections still re-reading it, and what moved the live month since (restatements, rule changes, an edited report). A copy to compare get_cost_report_data with, never a period lock. Needs viewCosts (“View costs”), and viewCostReports (“View cost reports”) too."),
				Annotations: readOnly("Get cost report snapshots"),
			}, handle(h.getCostReportSnapshots))
		}, reads, ofWorkspace},
		{"list_annotations", costfluent.CapabilityViewCostReports, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_annotations",
				Description: tenantText("List a workspace's annotations by date: notes pinned to a day on its cost reports or its whole workspace, and the markers a budget or cost alert leaves as it fires, each with its source, text or firing, reports, tags, link, keys and values. Narrowed by cost report, dates, text, sources, categories and tags; resolved ones only with include_resolved. Needs viewCostReports (“View cost reports”)."),
				Annotations: readOnly("List annotations"),
			}, handle(h.listAnnotations))
		}, reads, ofWorkspace},
		{"list_change_events", costfluent.CapabilityViewCostReports, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_change_events",
				Description: tenantText("List what changed in a workspace's connections over UTC days, newest first: GitHub production deployments and merged pull requests, and commitments starting or ending on the bill, each with its kind, subject, label, link and time. Read it beside list_annotations to explain a cost change. Needs viewCostReports (“View cost reports”)."),
				Annotations: readOnly("List change events"),
			}, handle(h.listChangeEvents))
		}, reads, ofWorkspace},
		{"list_events", costfluent.CapabilityViewWorkspace, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_events",
				Description: tenantText("List the last 30 days' events, newest first, including those no webhook received, each with its id (a delivery's event_id), type, time, workspace or connection, and data as a webhook carries it. A connection's, the plan's or the audit log's events need the capability that reads those. Needs viewWorkspace (“View workspaces”)."),
				Annotations: readOnly("List events"),
			}, handle(h.listEvents))
		}, reads, ofWorkspace},
		{"list_budgets", costfluent.CapabilityViewBudgets, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_budgets",
				Description: tenantText("List a workspace's budgets with their measure, amount, current spend, amount budgeted to date and state (onTrack, atRisk, over), the spend in other currencies it does not count (unconverted), and the date its spend counts from when the plan's history starts inside the period (historyFloor). The current spend and state leave the unconverted spend out, so a budget can read onTrack while its scope is over. costAmount is the cost a workspace or segment budget counts (billed, effective, list or contracted), null when it counts its report's. A budget whose measure is usage counts a quantity in its usageUnit, not money in its currency. Needs viewBudgets (“View budgets”)."),
				Annotations: readOnly("List budgets"),
			}, handle(h.listBudgets))
		}, reads, ofWorkspace},
		{"get_budget_grid", costfluent.CapabilityViewBudgets, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_budget_grid",
				Description: tenantText("Read a cost budget's grid: for its total, each line (one value of its split, with its owning team) and everything else, per period, the budget, the actual spend through today, the total's forecast with its range, and the delta (actual, else forecast, minus budget). Up to 12 periods, in the live amounts or a saved version's. A usage budget has none. Needs viewBudgets (“View budgets”)."),
				Annotations: readOnly("Get budget grid"),
			}, handle(h.getBudgetGrid))
		}, reads, ofWorkspace},
		{"list_anomalies", costfluent.CapabilityViewAnomalies, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_anomalies",
				Description: tenantText("List detected cost anomalies, newest first, with expected and actual cost, dated from start_date to end_date when given. A workspace token sees only its workspace's. Needs viewAnomalies (“View anomalies”)."),
				Annotations: readOnly("List anomalies"),
			}, handle(h.listAnomalies))
		}, reads, ofWorkspace},
		{"list_savings_items", costfluent.CapabilityViewSavingsItems, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_savings_items",
				Description: tenantText("List a workspace's savings queue: each finding's title, evidence, estimated monthly saving in its currency, confidence, risk, effort, status and source, newest first or largest saving first, narrowed by tab, source, kind, connection, the resources of a cost estimate or a minimum monthly saving. Needs viewSavingsItems (“View savings”)."),
				Annotations: readOnly("List savings items"),
			}, handle(h.listSavingsItems))
		}, reads, ofWorkspace},
		{"list_commitments", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_commitments",
				Description: tenantText("List the reservations, savings plans and committed use discounts held through a workspace's connections, earliest end first, with their term, payment option, hourly commitment, utilization, unused cost and days until expiry. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("List commitments"),
			}, handle(h.listCommitments))
		}, reads, ofWorkspace},
		{"get_commitment_coverage", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_commitment_coverage",
				Description: tenantText("Read how much of a workspace's eligible usage its commitments covered over a date range, with the effective savings rate, utilization and unused commitment, per period and provider and in total, at amortized cost in the presentation currency. The figures leave out the spend listed as unconverted and, when the plan's history starts inside the range, the days before historyFloor. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("Get commitment coverage"),
			}, handle(h.getCommitmentCoverage))
		}, reads, ofWorkspace},
		{"get_kubernetes_efficiency", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_kubernetes_efficiency",
				Description: tenantText("Read the cost, idle cost and CPU and memory used and peak against requested of a workspace's Kubernetes clusters over a date range, per cluster, namespace or workload, largest cost first. It returns at most 500 rows: truncated is true when more matched and the smallest were left out. The figures leave out the spend listed as unconverted and the days before historyFloor. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("Get Kubernetes efficiency"),
			}, handle(h.getKubernetesEfficiency))
		}, reads, ofWorkspace},
		{"list_bigquery_jobs", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_bigquery_jobs",
				Description: tenantText("List what a workspace's BigQuery query jobs cost over at most 35 days, job by job or per value of a label, with slot-hours, TiB billed, totals, failed or stopped jobs and the query cost no job explains. It returns at most 500 rows: truncated is true when more matched. A null cost is not known, not zero. projects says whose jobs could not be read. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("List BigQuery jobs"),
			}, handle(h.listBigQueryJobs))
		}, reads, ofWorkspace},
		{"get_bigquery_job", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_bigquery_job",
				Description: tenantText("Read one BigQuery job list_bigquery_jobs names: its cost and, where its connection shows statements, its SQL, the tables it read and what each stage used. live.outcome off means the connection does not show them. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("Get BigQuery job"),
			}, handle(h.getBigQueryJob))
		}, reads, ofWorkspace},
		{"get_cost_summary", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_cost_summary",
				Description: tenantText("A window's total cost and its change against the period before, its top services and cost per provider, and through which day the data is settled. With no workspace, an organization token reads every workspace it may." + dateIntervalNames + " Needs viewCosts (“View costs”)."),
				Annotations: readOnly("Get cost summary"),
			}, handle(h.getCostSummary))
		}, reads, ofWorkspace},
		{"translate_cost_filter", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "translate_cost_filter",
				Description: tenantText("Read a cost filter, written as CQL or as its JSON document, back in both spellings; one that does not parse is refused with the position. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("Translate cost filter"),
			}, handle(h.translateCostFilter))
		}, reads, ofWorkspace},
		{"list_segments", costfluent.CapabilityViewCostAllocation, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_segments",
				Description: tenantText("List a workspace's allocation segments: the team, product and cost centre each allocates cost to, and whether it is shared. Needs viewCostAllocation (“View cost allocation”)."),
				Annotations: readOnly("List segments"),
			}, handle(h.listSegments))
		}, reads, ofWorkspace},
		{"list_allocation_rules", costfluent.CapabilityViewCostAllocation, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_allocation_rules",
				Description: tenantText("List a workspace's allocation rules in the order they apply: the costs each one's filter matches and the segment it allocates them to. Needs viewCostAllocation (“View cost allocation”)."),
				Annotations: readOnly("List allocation rules"),
			}, handle(h.listAllocationRules))
		}, reads, ofWorkspace},
		{"list_allocation_lookups", costfluent.CapabilityViewCostAllocation, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_allocation_lookups",
				Description: tenantText("List a workspace's allocation lookup tables, each a column set keyed on one cost row field with the patterns that fill keys no entry names, in the order they are tried, without entries; or one by its ID with its entries and the days each is in force, at most 500: entries_truncated is true when entryCount holds more. Needs viewCostAllocation (“View cost allocation”)."),
				Annotations: readOnly("List allocation lookup tables"),
			}, handle(h.listAllocationLookups))
		}, reads, ofWorkspace},
		{"get_allocation_coverage", costfluent.CapabilityViewCostAllocation, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_allocation_coverage",
				Description: tenantText("Read how much of a workspace's cost over a date range the allocation rules claim, per billing currency: direct, shared and unallocated cost, and each segment's share. Needs viewCostAllocation (“View cost allocation”)."),
				Annotations: readOnly("Get allocation coverage"),
			}, handle(h.getAllocationCoverage))
		}, reads, ofWorkspace},
		{"preview_allocation_rule", costfluent.CapabilityViewCostAllocation, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "preview_allocation_rule",
				Description: tenantText("Show what an unsaved allocation rule would move over a date range before anyone creates it, per billing currency: the cost and rows it would claim, coverage before and after, each segment's allocation before and after, and the earlier rules that already claim part of what it matches. Saves nothing. Needs viewCostAllocation (“View cost allocation”) and viewCosts."),
				Annotations: readOnly("Preview allocation rule"),
			}, handle(h.previewAllocationRule))
		}, reads, ofWorkspace},
		{"trace_cost_line", costfluent.CapabilityViewCostAllocation, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "trace_cost_line",
				Description: tenantText("Trace one cost line typed by hand through a workspace's virtual tags and allocation rules: each virtual tag's value and the branch that gave it (a collapsed tag key, a rule by its index, or the default, and whether the value map rewrote it), and the saved rule and segment that claim the line. draft_virtual_tag_id adds what that tag's saved draft would give, and candidate_filter, candidate_segment_id and candidate_priority ask whether an unsaved rule would claim the line first. Reads no cost and saves nothing. Needs viewCostAllocation (“View cost allocation”), and manageTags (“Manage tags”) for a draft, viewCosts (“View costs”) for an unsaved rule."),
				Annotations: readOnly("Trace cost line"),
			}, handle(h.traceCostLine))
		}, reads, ofWorkspace},
		{"list_virtual_tags", costfluent.CapabilityViewTags, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_virtual_tags",
				Description: tenantText("List a workspace's virtual tags, each a key whose values rules derive from costs, or one by its ID. Needs viewTags (“View tags”)."),
				Annotations: readOnly("List virtual tags"),
			}, handle(h.listVirtualTags))
		}, reads, ofWorkspace},
		{"preview_virtual_tag", costfluent.CapabilityManageTags, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "preview_virtual_tag",
				Description: tenantText("Group a workspace's cost by an unsaved virtual tag over a window, 30 days to today by default, and return the cost each value would carry, largest first, and per rule what its filter matches; cost nothing matches is under the empty value. Saves nothing. Needs manageTags (“Manage tags”) and viewCosts."),
				Annotations: readOnly("Preview virtual tag"),
			}, handle(h.previewVirtualTag))
		}, reads, ofWorkspace},
		{"list_cost_alerts", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_cost_alerts",
				Description: tenantText("List a workspace's cost alerts, or one by its ID; archived ones only when asked. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("List cost alerts"),
			}, handle(h.listCostAlerts))
		}, reads, ofWorkspace},
		{"list_dashboards", costfluent.CapabilityViewDashboards, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_dashboards",
				Description: tenantText("List a workspace's dashboards, or one by its ID, each with console_url to open it. Needs viewDashboards (“View dashboards”)."),
				Annotations: readOnly("List dashboards"),
			}, handle(h.listDashboards))
		}, reads, ofWorkspace},
		{"list_cost_report_subscriptions", costfluent.CapabilityViewCostReportSubscriptions, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_cost_report_subscriptions",
				Description: tenantText("List a workspace's scheduled report deliveries: the report, schedule and channels of each. Needs viewCostReportSubscriptions (“View report schedules”)."),
				Annotations: readOnly("List report subscriptions"),
			}, handle(h.listCostReportSubscriptions))
		}, reads, ofWorkspace},
		{"list_cost_report_subscription_runs", costfluent.CapabilityViewCostReportSubscriptions, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_cost_report_subscription_runs",
				Description: tenantText("List a report subscription's deliveries of the last 30 days, newest first: when, whether it was a send now, and each channel's status and attempts. With run_id it answers that run instead: what it sent, as a channel kind shows it, with the figures it carried, which also needs viewCosts (“View costs”). Needs viewCostReportSubscriptions (“View report schedules”)."),
				Annotations: readOnly("List report subscription runs"),
			}, handle(h.listCostReportSubscriptionRuns))
		}, reads, ofWorkspace},
		{"preview_cost_report_subscription", costfluent.CapabilityViewCostReportSubscriptions, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "preview_cost_report_subscription",
				Description: tenantText("Show what an unsaved report subscription would send now, with today's figures, as an email, Slack or Teams channel shows it: its subject, headline figures and sections in order, the blocks given or the fixed body. It saves and sends nothing, so it is served while agents may not change objects. Needs viewCostReportSubscriptions (“View report schedules”), viewCosts (“View costs”) and viewCostReports (“View cost reports”)."),
				Annotations: readOnly("Preview report subscription"),
			}, handle(h.previewCostReportSubscription))
		}, reads, ofWorkspace},
		{"list_delivery_channels", costfluent.CapabilityViewMembers, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_delivery_channels",
				Description: tenantText("List the organization's notification channels (email, Slack, Teams or webhook): the IDs report subscriptions and cost alerts deliver to, with each one's name and whether it is on, never its address or secret. An organization token's read. Needs viewMembers (“View members”)."),
				Annotations: readOnly("List delivery channels"),
			}, handle(h.listDeliveryChannels))
		}, reads, ofOrganization},
		{"list_teams", costfluent.CapabilityViewMembers, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_teams",
				Description: tenantText("List the organization's teams: each one's ID, name, member count and whether it is the Everyone team, never who its members are. These are the IDs set_team_default_dashboard takes. An organization token's read. Needs viewMembers (“View members”)."),
				Annotations: readOnly("List teams"),
			}, handle(h.listTeams))
		}, reads, ofOrganization},
		{"list_saved_filters", costfluent.CapabilityViewCostReports, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_saved_filters",
				Description: tenantText("List a workspace's saved cost filters, each with its CQL. Needs viewCostReports (“View cost reports”)."),
				Annotations: readOnly("List saved filters"),
			}, handle(h.listSavedFilters))
		}, reads, ofWorkspace},
		{"list_connections", costfluent.CapabilityViewProviders, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_connections",
				Description: tenantText("List the organization's cloud and source connections with their status and last sync. Needs viewProviders (“View integrations”)."),
				Annotations: readOnly("List connections"),
			}, handle(h.listConnections))
		}, reads, ofWorkspace},
		{"get_collection_status", costfluent.CapabilityViewProviders, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_collection_status",
				Description: tenantText("Read each connection's cost freshness: how its cost arrives, the last day it covers and when the next delivery is due, or one connection's detail by its ID. An organization token's read. Needs viewProviders (“View integrations”)."),
				Annotations: readOnly("Get collection status"),
			}, handle(h.getCollectionStatus))
		}, reads, ofOrganization},
		{"list_business_metrics", costfluent.CapabilityViewCostReports, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_business_metrics",
				Description: tenantText("List a workspace's business metrics, the units a unit cost divides by. Needs viewCostReports (“View cost reports”)."),
				Annotations: readOnly("List business metrics"),
			}, handle(h.listBusinessMetrics))
		}, reads, ofWorkspace},
		{"list_business_metric_values", costfluent.CapabilityViewCostReports, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_business_metric_values",
				Description: tenantText("List a business metric's values, oldest first, from start_date to end_date when given. Needs viewCostReports (“View cost reports”)."),
				Annotations: readOnly("List business metric values"),
			}, handle(h.listBusinessMetricValues))
		}, reads, ofWorkspace},
		{"get_tag_policy", costfluent.CapabilityViewTags, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_tag_policy",
				Description: tenantText("Read a workspace's tag policy: the tag keys cost rows must carry, per provider and account. Needs viewTags (“View tags”)."),
				Annotations: readOnly("Get tag policy"),
			}, handle(h.getTagPolicy))
		}, reads, ofWorkspace},
		{"get_plan_usage", costfluent.CapabilityViewOrganization, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_plan_usage",
				Description: tenantText("Read the organization's plan and its limits, and how much of each is used this period. An organization token's read. Needs viewOrganization (“View organization”)."),
				Annotations: readOnly("Get plan usage"),
			}, handle(h.getPlanUsage))
		}, reads, ofOrganization},
		{"get_cost_forecast", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_cost_forecast",
				Description: tenantText("Project a workspace's cost for this month and the months after it. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("Get cost forecast"),
			}, handle(h.getCostForecast))
		}, reads, ofWorkspace},
		{"list_cost_alert_events", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_cost_alert_events",
				Description: tenantText("List a cost alert's firings: when, the threshold, the value that crossed it, and the status. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("List cost alert events"),
			}, handle(h.listCostAlertEvents))
		}, reads, ofWorkspace},
		{"preview_cost_alert", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "preview_cost_alert",
				Description: tenantText("Replay an unsaved cost alert, as create_cost_alert takes it, over the last settled days, 45 when days is omitted: which days and groups it would fire on and notify, and one day's message as a channel would show it (message_day, else the latest that notifies; app_key email, slack or teams). It saves nothing, so it is served while agents may not change objects. A tagCoverageBelow alert is refused. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("Preview cost alert"),
			}, handle(h.previewCostAlert))
		}, reads, ofWorkspace},
		{"list_tag_keys", costfluent.CapabilityViewOrganization, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_tag_keys",
				Description: tenantText("List the tag keys the organization's costs carry. An organization token's read. Needs viewOrganization (“View organization”)."),
				Annotations: readOnly("List tag keys"),
			}, handle(h.listTagKeys))
		}, reads, ofOrganization},
		{"list_cost_estimates", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_cost_estimates",
				Description: tenantText("List a workspace's cost estimates of planned infrastructure changes, or one by its ID with its resources: the planned monthly cost and, once reconciled, the measured one. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("List cost estimates"),
			}, handle(h.listCostEstimates))
		}, reads, ofWorkspace},
		{"get_cost_change", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_cost_change",
				Description: tenantText("Why a month's cost moved: its change against the period before, split by service, resource, account or owner, largest first, per currency; components and residual add up to it. Needs change investigation in the plan and viewCosts (“View costs”)."),
				Annotations: readOnly("Get cost change"),
			}, handle(h.getCostChange))
		}, reads, ofWorkspace},
		{"list_cost_movers", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_cost_movers",
				Description: tenantText("The largest cost increases of a window against the one before, by service and by account; the last 30 days without dates. Needs change investigation in the plan and viewCosts (“View costs”)."),
				Annotations: readOnly("List cost movers"),
			}, handle(h.listCostMovers))
		}, reads, ofWorkspace},
		{"list_dimension_values", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_dimension_values",
				Description: tenantText("List one grouping slot's values with their cost, such as the services or a tag key's values. Needs viewCosts (“View costs”)."),
				Annotations: readOnly("List dimension values"),
			}, handle(h.listDimensionValues))
		}, reads, ofWorkspace},
		{"preview_cost_report", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "preview_cost_report",
				Description: tenantText("Run an unsaved report definition, as create_cost_report takes it, and return its data as get_cost_report_data does, with console_url to open it in the console." + dateIntervalNames + " Needs viewCosts (“View costs”), and viewCostReports (“View cost reports”) for a unit cost."),
				Annotations: readOnly("Preview cost report"),
			}, handle(h.previewCostReport))
		}, reads, ofWorkspace},
		{"get_cost_change_tree", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_cost_change_tree",
				Description: tenantText("A change as risers and fallers down one to four groupings, each value with its largest children: a saved report's, or start_date to end_date against the period before. Needs change investigation in the plan and viewCosts (“View costs”). A saved report needs viewCostReports too."),
				Annotations: readOnly("Get cost change tree"),
			}, handle(h.getCostChangeTree))
		}, reads, ofWorkspace},
		{"get_dashboard_widget_data", costfluent.CapabilityViewDashboards, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_dashboard_widget_data",
				Description: tenantText("Read a dashboard report widget's data in the dashboard's window, as get_cost_report_data returns a report's, with console_url. Needs viewDashboards (“View dashboards”) and viewCosts, and viewCostReports for a widget charting a business metric."),
				Annotations: readOnly("Get dashboard widget data"),
			}, handle(h.getDashboardWidgetData))
		}, reads, ofWorkspace},
		{"suggest_group_by", costfluent.CapabilityViewCosts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "suggest_group_by",
				Description: tenantText("Rank which grouping explains a month's cost change best, by the share its top three services, resources, accounts or owners hold, each with its group_by slot. Needs change investigation in the plan and viewCosts (“View costs”)."),
				Annotations: readOnly("Suggest group by"),
			}, handle(h.suggestGroupBy))
		}, reads, ofWorkspace},
		{"create_annotation", costfluent.CapabilityUpdateCostReport, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "create_annotation",
				Description: writeText("Pin a dated note to one to ten of a workspace's saved cost reports, or with whole_workspace to all of them, as a deploy or an incident is, and return it as stored. occurred_at may stand in for date. Needs updateCostReport (“Update cost reports”)."),
				Annotations: changes("Create annotation", false, false),
			}, handle(h.createAnnotation))
		}, writes, ofWorkspace},
		{"create_cost_report", costfluent.CapabilityCreateCostReport, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "create_cost_report",
				Description: writeText("Save a new cost report in a workspace, with its title, window, grouping, filter, chart and settings, and return it as stored." + dateIntervalNames + " Needs createCostReport (“Create cost reports”); reading the new report back needs viewCostReports (“View cost reports”)."),
				Annotations: changes("Create cost report", false, false),
			}, handle(h.createCostReport))
		}, writes, ofWorkspace},
		{"update_cost_report", costfluent.CapabilityUpdateCostReport, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "update_cost_report",
				Description: writeText("Change a saved cost report: only the fields given change." + dateIntervalNames + " Changing a setting first reads the report to keep the rest, which needs viewCostReports (“View cost reports”) too. Needs updateCostReport (“Update cost reports”)."),
				Annotations: changes("Update cost report", true, true),
			}, handle(h.updateCostReport))
		}, writes, ofWorkspace},
		{"create_budget", costfluent.CapabilityCreateBudget, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "create_budget",
				Description: writeText("Create a budget in a workspace: one amount for each period of a cadence from start_date, today when omitted, over the whole workspace, a saved cost report or an allocation segment, with alert thresholds that notify the given channels. Needs createBudget (“Create budgets”)."),
				Annotations: changes("Create budget", false, false),
			}, handle(h.createBudget))
		}, writes, ofWorkspace},
		{"update_budget", costfluent.CapabilityUpdateBudget, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "update_budget",
				Description: writeText("Change a budget: its name, every period's amount, the saved cost report or segment it measures, the cost amount it counts, or more alert thresholds. Only the fields given change; adding thresholds keeps every threshold the budget has, which reads the budget first and needs viewBudgets (“View budgets”) too. Needs updateBudget (“Update budgets”)."),
				Annotations: changes("Update budget", true, true),
			}, handle(h.updateBudget))
		}, writes, ofWorkspace},
		{"create_cost_alert", costfluent.CapabilityManageAlerts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "create_cost_alert",
				Description: writeText("Create a cost alert: it watches a workspace's cost, narrowed by connections and a filter, and notifies its channels when it crosses its threshold. A condition alert takes the condition: fields; it or an anomaly alert takes one group_by to fire per value. Needs manageAlerts (“Manage cost alerts”); reading it back needs viewCosts (“View costs”)."),
				Annotations: changes("Create cost alert", false, false),
			}, handle(h.createCostAlert))
		}, writes, ofWorkspace},
		{"update_cost_alert", costfluent.CapabilityManageAlerts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "update_cost_alert",
				Description: writeText("Change a cost alert: only the fields given change, but a condition: field replaces the whole condition; add_app_ids reads the alert first, with viewCosts (“View costs”). Needs manageAlerts (“Manage cost alerts”)."),
				Annotations: changes("Update cost alert", true, true),
			}, handle(h.updateCostAlert))
		}, writes, ofWorkspace},
		{"pause_cost_alert", costfluent.CapabilityManageAlerts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "pause_cost_alert",
				Description: writeText("Stop evaluating a cost alert, so it notifies nothing until resume_cost_alert resumes it. Needs manageAlerts (“Manage cost alerts”)."),
				Annotations: changes("Pause cost alert", true, true),
			}, handle(h.pauseCostAlert))
		}, writes, ofWorkspace},
		{"resume_cost_alert", costfluent.CapabilityManageAlerts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "resume_cost_alert",
				Description: writeText("Resume evaluating a cost alert pause_cost_alert paused. Needs manageAlerts (“Manage cost alerts”)."),
				Annotations: changes("Resume cost alert", true, true),
			}, handle(h.resumeCostAlert))
		}, writes, ofWorkspace},
		{"archive_cost_alert", costfluent.CapabilityManageAlerts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "archive_cost_alert",
				Description: writeText("Archive a cost alert: it keeps its history, leaves the alert list and is never evaluated until restore_cost_alert brings it back. Needs manageAlerts (“Manage cost alerts”)."),
				Annotations: changes("Archive cost alert", true, true),
			}, handle(h.archiveCostAlert))
		}, writes, ofWorkspace},
		{"restore_cost_alert", costfluent.CapabilityManageAlerts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "restore_cost_alert",
				Description: writeText("Restore an archived cost alert, armed, so its next crossing notifies. Needs manageAlerts (“Manage cost alerts”)."),
				Annotations: changes("Restore cost alert", true, true),
			}, handle(h.restoreCostAlert))
		}, writes, ofWorkspace},
		{"duplicate_cost_alert", costfluent.CapabilityManageAlerts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "duplicate_cost_alert",
				Description: writeText("Create a paused copy of a cost alert, named “Copy of” it, with its threshold, scope, condition, grouping, severity and channels and none of its history. Needs manageAlerts (“Manage cost alerts”) and manage access to the alert; reading the copy back needs viewCosts (“View costs”)."),
				Annotations: changes("Duplicate cost alert", false, false),
			}, handle(h.duplicateCostAlert))
		}, writes, ofWorkspace},
		{"send_cost_alert_test", costfluent.CapabilityManageAlerts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "send_cost_alert_test",
				Description: writeText("Send a cost alert's message to its channels now, marked a test, with its current figures; it records no firing. An alert with no channel is refused. Needs manageAlerts (“Manage cost alerts”)."),
				Annotations: changes("Send cost alert test", false, false),
			}, handle(h.sendCostAlertTest))
		}, writes, ofWorkspace},
		{"mark_cost_alert_event_expected", costfluent.CapabilityManageAlerts, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "mark_cost_alert_event_expected",
				Description: writeText("Mark an open cost alert firing as expected: it is acknowledged, and a note (the reason given, or a default sentence) goes on the saved reports that chart the alert, which the result lists. A firing already marked is refused. Needs manageAlerts (“Manage cost alerts”) and updateCostReport (“Update cost reports”)."),
				Annotations: changes("Mark cost alert firing expected", false, true),
			}, handle(h.markCostAlertEventExpected))
		}, writes, ofWorkspace},
		{"create_dashboard", costfluent.CapabilityCreateDashboard, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "create_dashboard",
				Description: writeText("Create an empty dashboard in a workspace with the date range and bin every widget shows, which add_dashboard_widget fills; it does not become the workspace's default." + dateIntervalNames + " Needs createDashboard (“Create dashboards”); reading it back needs viewDashboards (“View dashboards”)."),
				Annotations: changes("Create dashboard", false, false),
			}, handle(h.createDashboard))
		}, writes, ofWorkspace},
		{"add_dashboard_widget", costfluent.CapabilityUpdateDashboard, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "add_dashboard_widget",
				Description: writeText("Add a widget to a dashboard: a saved cost report drawn as a chart, a table or a KPI, a budget's standing, or a text widget. Without a position it goes below the widgets the dashboard has, half its width, which reads the dashboard first and needs viewDashboards (“View dashboards”) too. Needs updateDashboard (“Update dashboards”), and viewCostReports (“View cost reports”) for a report or viewBudgets (“View budgets”) for a budget, which the API checks."),
				Annotations: changes("Add dashboard widget", false, false),
			}, handle(h.addDashboardWidget))
		}, writes, ofWorkspace},
		{"acknowledge_anomaly", costfluent.CapabilityAcknowledgeAnomaly, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "acknowledge_anomaly",
				Description: writeText("Mark a cost anomaly, as list_anomalies names it, as acknowledged, so it no longer counts as open. Needs acknowledgeAnomaly (“Acknowledge anomalies”)."),
				Annotations: changes("Acknowledge anomaly", true, true),
			}, handle(h.acknowledgeAnomaly))
		}, writes, ofWorkspace},
		{"set_savings_item_status", costfluent.CapabilityRespondToSavingsItem, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "set_savings_item_status",
				Description: writeText("Answer a savings finding, as list_savings_items names it: accepted records that the workspace will act on an open finding, implemented that the change an accepted finding recommends was made, rejected declines an open or accepted finding with the reason given. A finding already closed is refused. Needs respondToSavingsItem (“Respond to savings”)."),
				Annotations: changes("Set savings item status", true, true),
			}, handle(h.setSavingsItemStatus))
		}, writes, ofWorkspace},
		{"assign_savings_item_owner", costfluent.CapabilityManageSavingsItems, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "assign_savings_item_owner",
				Description: writeText("Set who acts on a savings finding, as list_savings_items names it, replacing the owner it has, and return the finding as stored. A finding already closed is refused. Needs manageSavingsItems (“Manage savings”)."),
				Annotations: changes("Assign savings item owner", true, true),
			}, handle(h.assignSavingsItemOwner))
		}, writes, ofWorkspace},
		{"create_segment", costfluent.CapabilityManageCostAllocation, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "create_segment",
				Description: writeText("Create an allocation segment in a workspace. A direct one needs all three of an owner (team_id or team_label, not both), a product and a cost_centre; with is_shared, a shared pool names none of them and takes an optional label and a split across direct segments instead. Allocation rules then send cost to it. Needs manageCostAllocation (“Manage cost allocation”)."),
				Annotations: changes("Create segment", false, false),
			}, handle(h.createSegment))
		}, writes, ofWorkspace},
		{"update_segment", costfluent.CapabilityManageCostAllocation, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "update_segment",
				Description: writeText("Change an allocation segment, as list_segments names it: its owner, product or cost centre, or a shared one's label or split. Only the fields given change; a new split restates every past month at once. Needs manageCostAllocation (“Manage cost allocation”)."),
				Annotations: changes("Update segment", true, true),
			}, handle(h.updateSegment))
		}, writes, ofWorkspace},
		{"create_allocation_rule", costfluent.CapabilityManageCostAllocation, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "create_allocation_rule",
				Description: writeText("Create an allocation rule that sends the costs its filter matches to a segment. It is created disabled, a draft that moves no cost, unless is_enabled is true; preview_allocation_rule shows what it would move, and update_allocation_rule enables it. Enabling restates history at once. Needs manageCostAllocation (“Manage cost allocation”)."),
				Annotations: changes("Create allocation rule", false, false),
			}, handle(h.createAllocationRule))
		}, writes, ofWorkspace},
		{"update_allocation_rule", costfluent.CapabilityManageCostAllocation, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "update_allocation_rule",
				Description: writeText("Change an allocation rule, as list_allocation_rules names it, or enable or disable it. Only the fields given change: the rule is read from the workspace's list first, which needs viewCostAllocation (“View cost allocation”) too, so a change made between that read and this write is overwritten. Needs manageCostAllocation (“Manage cost allocation”)."),
				Annotations: changes("Update allocation rule", true, true),
			}, handle(h.updateAllocationRule))
		}, writes, ofWorkspace},
		{"reorder_allocation_rules", costfluent.CapabilityManageCostAllocation, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "reorder_allocation_rules",
				Description: writeText("Set the order a workspace's allocation rules apply in, the first claiming a cost first. rule_ids names every rule of the workspace exactly once, as list_allocation_rules names them; the order restates history at once. Needs manageCostAllocation (“Manage cost allocation”)."),
				Annotations: changes("Reorder allocation rules", true, true),
			}, handle(h.reorderAllocationRules))
		}, writes, ofWorkspace},
		{"create_virtual_tag", costfluent.CapabilityManageTags, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "create_virtual_tag",
				Description: writeText("Create a virtual tag in a workspace, the definition preview_virtual_tag takes: a key whose value comes from provider tag keys, then rules, then default_value. Needs manageTags (“Manage tags”); reading the new tag back needs viewTags (“View tags”)."),
				Annotations: changes("Create virtual tag", false, false),
			}, handle(h.createVirtualTag))
		}, writes, ofWorkspace},
		{"update_virtual_tag", costfluent.CapabilityManageTags, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "update_virtual_tag",
				Description: writeText("Change a virtual tag, as list_virtual_tags names it: its key, description, default value or provider tag keys, or more rules after its own. Only the fields given change; adding rules keeps every rule the tag has, which reads the tag first and needs viewTags (“View tags”) too. Needs manageTags (“Manage tags”)."),
				Annotations: changes("Update virtual tag", true, true),
			}, handle(h.updateVirtualTag))
		}, writes, ofWorkspace},
		{"create_cost_report_subscription", costfluent.CapabilityManageCostReportSubscriptions, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "create_cost_report_subscription",
				Description: writeText("Schedule a saved cost report's delivery to existing channels, as list_delivery_channels names them: daily, on weekdays, weekly, monthly or only on demand, at an hour of a time zone, with its day and the blocks the message holds. Needs manageCostReportSubscriptions (“Manage report schedules”); reading the new subscription back needs viewCostReportSubscriptions (“View report schedules”)."),
				Annotations: changes("Create report subscription", false, false),
			}, handle(h.createCostReportSubscription))
		}, writes, ofWorkspace},
		{"update_cost_report_subscription", costfluent.CapabilityManageCostReportSubscriptions, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "update_cost_report_subscription",
				Description: writeText("Change a report subscription, as list_cost_report_subscriptions names it: its name, schedule, day, hour, time zone or blocks, or more channels. Only the fields given change; adding channels keeps every channel it has, which reads it first and needs viewCostReportSubscriptions (“View report schedules”) too. Needs manageCostReportSubscriptions (“Manage report schedules”)."),
				Annotations: changes("Update report subscription", true, true),
			}, handle(h.updateCostReportSubscription))
		}, writes, ofWorkspace},
		{"activate_cost_report_subscription", costfluent.CapabilityManageCostReportSubscriptions, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "activate_cost_report_subscription",
				Description: writeText("Resume a report subscription's scheduled deliveries. Needs manageCostReportSubscriptions (“Manage report schedules”)."),
				Annotations: changes("Activate report subscription", true, true),
			}, handle(h.activateCostReportSubscription))
		}, writes, ofWorkspace},
		{"deactivate_cost_report_subscription", costfluent.CapabilityManageCostReportSubscriptions, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "deactivate_cost_report_subscription",
				Description: writeText("Stop a report subscription's scheduled deliveries until activate_cost_report_subscription resumes them. Needs manageCostReportSubscriptions (“Manage report schedules”)."),
				Annotations: changes("Deactivate report subscription", true, true),
			}, handle(h.deactivateCostReportSubscription))
		}, writes, ofWorkspace},
		{"send_cost_report_subscription_now", costfluent.CapabilityManageCostReportSubscriptions, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "send_cost_report_subscription_now",
				Description: writeText("Send a report subscription once, outside its schedule, to every channel it names, paused or on demand too: it goes out within five minutes as a run of its own. Refused while an earlier send waits or when it names no channel. Sends and resends share 10 an hour per organization. Needs manageCostReportSubscriptions (“Manage report schedules”)."),
				Annotations: changes("Send report subscription now", false, false),
			}, handle(h.sendCostReportSubscriptionNow))
		}, writes, ofWorkspace},
		{"resend_cost_report_subscription_run", costfluent.CapabilityManageCostReportSubscriptions, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "resend_cost_report_subscription_run",
				Description: writeText("Send a run, as list_cost_report_subscription_runs names it, again: every failed delivery, or with app_ids only those channels, a channel the run never reached getting the run's own figures. Refused when nothing is left to resend. Shares send now's 10 an hour per organization. Needs manageCostReportSubscriptions (“Manage report schedules”)."),
				Annotations: changes("Resend report subscription run", false, false),
			}, handle(h.resendCostReportSubscriptionRun))
		}, writes, ofWorkspace},
		{"update_dashboard", costfluent.CapabilityUpdateDashboard, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "update_dashboard",
				Description: writeText("Change a dashboard, as list_dashboards names it: its title, description, window, date grouping, tags or owner, or comparison_mode, context_group_by and amount, which change together, so one left out is cleared. Only the fields given change." + dateIntervalNames + " Needs updateDashboard (“Update dashboards”)."),
				Annotations: changes("Update dashboard", true, true),
			}, handle(h.updateDashboard))
		}, writes, ofWorkspace},
		{"update_dashboard_widget", costfluent.CapabilityUpdateDashboard, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "update_dashboard_widget",
				Description: writeText("Change a dashboard widget, as list_dashboards names it for one dashboard: its title, how a report widget draws (chart, table or kpi), a text widget's words, a report widget's options, or its place, given as all four of column, row, width and height. Only the fields given change, but any range_ argument replaces the widget's whole range and any table_ argument its whole table, so give every member to keep. Needs updateDashboard (“Update dashboards”)."),
				Annotations: changes("Update dashboard widget", true, true),
			}, handle(h.updateDashboardWidget))
		}, writes, ofWorkspace},
		{"set_default_dashboard", costfluent.CapabilityUpdateDashboard, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "set_default_dashboard",
				Description: writeText("Make a dashboard the one its workspace opens on, or with is_default false stop it being that. Needs updateDashboard (“Update dashboards”)."),
				Annotations: changes("Set default dashboard", true, true),
			}, handle(h.setDefaultDashboard))
		}, writes, ofWorkspace},
		{"set_dashboard_saved_filter", costfluent.CapabilityUpdateDashboard, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "set_dashboard_saved_filter",
				Description: writeText("Narrow every widget of a dashboard by a saved filter of its workspace, as list_saved_filters names it, or with no saved_filter_id detach the one it has; the filter itself stays. Needs updateDashboard (“Update dashboards”)."),
				Annotations: changes("Set dashboard saved filter", true, true),
			}, handle(h.setDashboardSavedFilter))
		}, writes, ofWorkspace},
		{"set_team_default_dashboard", costfluent.CapabilityManageWorkspaceAccess, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "set_team_default_dashboard",
				Description: writeText("Set the dashboard of a workspace a team's members open after signing in, unless they chose their own, or remove it with clear. The team needs access to the workspace, and the Everyone team never has one. An organization token's write. Needs manageWorkspaceAccess (“Manage workspace access”) and viewDashboards (“View dashboards”)."),
				Annotations: changes("Set team default dashboard", true, true),
			}, handle(h.setTeamDefaultDashboard))
		}, writes, ofOrganization},
		{"update_annotation", costfluent.CapabilityUpdateCostReport, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "update_annotation",
				Description: writeText("Change a note, as list_annotations names it: its date, text, category or the saved reports it stands on. Only the fields given change: the note is read first with its version, which needs viewCostReports (“View cost reports”) too. A budget's or alert's note is refused, as the API answers. Needs updateCostReport (“Update cost reports”)."),
				Annotations: changes("Update annotation", true, true),
			}, handle(h.updateAnnotation))
		}, writes, ofWorkspace},
		{"resolve_annotation", costfluent.CapabilityUpdateCostReport, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "resolve_annotation",
				Description: writeText("Mark a note resolved, so the charts no longer show it as open; reopen_annotation undoes it. Needs updateCostReport (“Update cost reports”)."),
				Annotations: changes("Resolve annotation", true, true),
			}, handle(h.resolveAnnotation))
		}, writes, ofWorkspace},
		{"reopen_annotation", costfluent.CapabilityUpdateCostReport, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "reopen_annotation",
				Description: writeText("Reopen a resolved note. Needs updateCostReport (“Update cost reports”)."),
				Annotations: changes("Reopen annotation", true, true),
			}, handle(h.reopenAnnotation))
		}, writes, ofWorkspace},
		{"import_business_metric_values", costfluent.CapabilityManageBusinessMetrics, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "import_business_metric_values",
				Description: writeText("Store a business metric's values, by the day or by the hour as list_business_metrics gives its granularity: each replaces the amount it holds for its day or hour and labels, so sending them again changes nothing, and one refused value refuses them all. A metric a connection fills is refused. Needs manageBusinessMetrics (“Manage business metrics”)."),
				Annotations: changes("Import business metric values", true, true),
			}, handle(h.importBusinessMetricValues))
		}, writes, ofWorkspace},
		// The docs and skills tools come last: Build serves them after the gated tools, to any token
		// served one.
		{"search_docs", NoCapability, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "search_docs",
				Description: docsText("Search Costfluent's documentation for how to set up and use Costfluent: connecting AWS, Azure, Google Cloud and Kubernetes, the Terraform provider, the Public API, cost reports, budgets, alerts and the rest. Returns the sections that match best, at most two of a page, each with its page title, heading, URL and an excerpt; get_doc_page reads one. The search matches words, not meaning: ask in the product's words (budget, cost report, connection), and try other words when nothing fits. Cite the URL in an answer. Pages may be up to an hour older than the site."),
				Annotations: readOnly("Search Costfluent docs"),
			}, handle(h.searchDocs))
		}, reads, ofWorkspace},
		{"get_doc_page", NoCapability, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_doc_page",
				Description: docsText("Read a page of Costfluent's documentation as markdown, by the URL search_docs returns or the page's path; a URL with a #section reads only that section. Lists every section of the page with its URL. A long page is cut at a section and says truncated, and a section's URL reads the rest. Reads only listed pages on the docs site, never another URL."),
				Annotations: readOnly("Read a Costfluent docs page"),
			}, handle(h.getDocPage))
		}, reads, ofWorkspace},
		// The skills tools follow: Costfluent's own guides, built into the server, for any token.
		{"list_skills", NoCapability, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "list_skills",
				Description: skillsText("List the Costfluent agent skills: step-by-step guides for cost jobs, such as investigating a cost change, checking budgets, a monthly review, building a report or dashboard, and a recipe library of ready jobs. Each has its name, what it does, whether it saves something after the user agrees, and its files. Read the one that fits a job with get_skill before starting it, and follow it."),
				Annotations: readOnly("List agent skills"),
			}, handle(h.listSkills))
		}, reads, ofWorkspace},
		{"get_skill", NoCapability, func(s *mcp.Server) {
			mcp.AddTool(s, &mcp.Tool{
				Name:        "get_skill",
				Description: skillsText("Read a Costfluent agent skill as markdown: its SKILL.md, or another of its files list_skills names, such as a recipe card. Reads only the skills' own files."),
				Annotations: readOnly("Read an agent skill"),
			}, handle(h.getSkill))
		}, reads, ofWorkspace},
	}
}

var errWorkspaceRequired = errors.New("workspace_id is required with an organization token; list_workspaces names the workspaces")

// workspace is the workspace a workspace-scoped tool reads: the one asked for, else the token's.
func (h *handlers) workspace(asked string) (string, error) {
	if asked != "" {
		return asked, nil
	}
	if h.me.WorkspaceID != nil {
		return *h.me.WorkspaceID, nil
	}
	return "", errWorkspaceRequired
}

// Page is one page of a listing. NextPage is the page to ask for next, absent on the last.
type Page[T any] struct {
	Items    []T `json:"items"`
	NextPage int `json:"next_page,omitempty"`
}

func pageOf[T any](resp *costfluent.ListResponse[T], page int) Page[T] {
	p := Page[T]{Items: resp.Data}
	if p.Items == nil {
		p.Items = []T{}
	}
	if resp.Links.HasNextPage() {
		p.NextPage = page + 1
	}
	return p
}

// pageOrFirst is the page asked for, or the first when none was.
func pageOrFirst(page int) int {
	if page < 1 {
		return 1
	}
	return page
}

type ListWorkspacesInput struct {
	PageArg
}

func (h *handlers) listWorkspaces(ctx context.Context, in ListWorkspacesInput) (Page[costfluent.Workspace], error) {
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListWorkspaces(ctx, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[costfluent.Workspace]{}, err
	}
	return pageOf(resp, page), nil
}

type QueryCostsInput struct {
	DateRange
	WorkspaceArg
	Granularity string `json:"granularity,omitempty" jsonschema:"the period of each row: day, week, month, quarter, cumulative for daily points that each carry the window's running total, or hour for UTC hours (each row's hour) over at most 31 days within the last 62, from the connections with hourly cost on, meta.connectionsWithoutHours naming the others; day when omitted"`
	GroupingArgs
	FilterArg
	Measure  string `json:"measure,omitempty" jsonschema:"cost, usage (consumed quantity), normalizedUsage (EC2 and RDS instance hours weighted by size) or count (distinct resources); cost when omitted"`
	CountOf  string `json:"count_of,omitempty" jsonschema:"for measure count, what to count instead of resources, written as group_by: SubAccount, Tag:<key>"`
	Amortize *bool  `json:"amortize,omitempty" jsonschema:"true (the default) for effective cost, false for billed"`
	Amount   string `json:"amount,omitempty" jsonschema:"billed, effective, list or contracted cost, over amortize; meta.amountUnstated names providers left out"`
	PageArg
	Limit int `json:"limit,omitempty" jsonschema:"rows per page, at most 5000; 500 when omitted"`
}

// CostsResult is one page of cost rows and what the query covered.
type CostsResult struct {
	Rows     []costfluent.CostDataPoint `json:"rows"`
	Meta     costfluent.CostDataMeta    `json:"meta"`
	NextPage int                        `json:"next_page,omitempty"`
}

var errCustomNeedsDates = errors.New("date_interval custom needs both start_date and end_date; or name another date_interval and send no dates")

// errNamedRangePage sends a later page to the dates the first one resolved: a named range resolves
// again on every call, so after midnight page 2 by name would read the window a day on.
var errNamedRangePage = errors.New("a named date_interval reads page 1 only; read later pages with date_interval custom and the startDate and endDate in page 1's meta, so every page covers the same days")

func (h *handlers) queryCosts(ctx context.Context, in QueryCostsInput) (CostsResult, error) {
	page := pageOrFirst(in.Page)
	limit := in.Limit
	if limit <= 0 {
		limit = defaultCostRows
	}
	limit = min(limit, maxCostRows)
	// The API takes a custom window as its two dates alone and refuses custom by name; without both
	// it would refuse the read in terms of a dateInterval the assistant never sent.
	interval := in.DateInterval
	if interval == customInterval {
		if in.StartDate == "" || in.EndDate == "" {
			return CostsResult{}, errCustomNeedsDates
		}
		interval = ""
	} else if interval != "" && page > 1 {
		return CostsResult{}, errNamedRangePage
	}
	query := &costfluent.CostDataQuery{
		CostFilterOptions: costfluent.CostFilterOptions{
			StartDate: in.StartDate, EndDate: in.EndDate, DateInterval: interval, WorkspaceID: in.WorkspaceID,
			Filter: in.Filter, Amortize: in.Amortize, Amount: in.Amount,
		},
		Granularity: in.Granularity,
		Measure:     in.Measure,
		CountOf:     countOf(in.CountOf),
		GroupBy:     groupings(in.GroupBy),
		PageOptions: costfluent.PageOptions{Page: page, Limit: limit},
	}
	resp, err := h.client.QueryCostData(ctx, query)
	if err != nil {
		return CostsResult{}, err
	}
	result := CostsResult{Rows: resp.Data, Meta: resp.Meta}
	if result.Rows == nil {
		result.Rows = []costfluent.CostDataPoint{}
	}
	if resp.Links.HasNextPage() {
		result.NextPage = page + 1
	}
	return result, nil
}

// groupings reads Dimension or Dimension:key, the way a cost row's dimensions spell a slot.
func groupings(raw []string) []costfluent.Grouping {
	out := make([]costfluent.Grouping, 0, len(raw))
	for _, r := range raw {
		dim, key, keyed := strings.Cut(strings.TrimSpace(r), ":")
		g := costfluent.Grouping{Dimension: dim}
		if keyed && key != "" {
			g.Key = &key
		}
		out = append(out, g)
	}
	return out
}

// countOf reads what a count counts, written as a grouping is, or nil for resources.
func countOf(raw string) *costfluent.Grouping {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return &groupings([]string{raw})[0]
}

type ListCostReportsInput struct {
	WorkspaceArg
	CostReportID string `json:"cost_report_id,omitempty" jsonschema:"only this saved report, read by its ID; page does not apply"`
	PageArg
}

// CostReports is one page of a workspace's saved cost reports. NextPage is the page to ask for next,
// absent on the last. It keeps the reports key it had before it paged, so a reader of one answer
// per workspace still reads it.
type CostReports struct {
	Reports  []LinkedCostReport `json:"reports"`
	NextPage int                `json:"next_page,omitempty"`
}

// LinkedCostReport is a saved report and where the console opens it.
type LinkedCostReport struct {
	costfluent.CostReport
	ConsoleURL string `json:"console_url,omitempty"`
}

func (h *handlers) linkReports(reports []costfluent.CostReport, ws string) []LinkedCostReport {
	out := make([]LinkedCostReport, 0, len(reports))
	for _, r := range reports {
		out = append(out, LinkedCostReport{CostReport: r, ConsoleURL: h.consoleLink("/cost-reports/", r.ID, ws)})
	}
	return out
}

// listCostReports reads one page, as every list tool does: a workspace's reports are unbounded in
// number and each carries a filter of up to about a megabyte, so reading them all at once holds all
// of that in memory, which for the hosted server is a container every organization shares.
func (h *handlers) listCostReports(ctx context.Context, in ListCostReportsInput) (CostReports, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return CostReports{}, err
	}
	if in.CostReportID != "" {
		report, err := h.client.GetCostReport(ctx, ws, in.CostReportID)
		if err != nil {
			return CostReports{}, err
		}
		return CostReports{Reports: h.linkReports([]costfluent.CostReport{*report}, ws)}, nil
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListCostReportsPage(ctx, ws, nil, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return CostReports{}, err
	}
	p := pageOf(resp, page)
	return CostReports{Reports: h.linkReports(p.Items, ws), NextPage: p.NextPage}, nil
}

type CostReportDataInput struct {
	CostReportID string `json:"cost_report_id" jsonschema:"the saved report's ID, as list_cost_reports names it"`
	WorkspaceArg
}

type CostReportSQLInput struct {
	CostReportID string `json:"cost_report_id" jsonschema:"the saved report's ID, as list_cost_reports names it"`
	Dialect      string `json:"dialect" jsonschema:"the engine: bigquery, snowflake, athena, duckdb or clickhouse"`
	WorkspaceArg
}

type CostReportSnapshotsInput struct {
	CostReportID string `json:"cost_report_id" jsonschema:"the saved report's ID, as list_cost_reports names it"`
	Month        string `json:"month,omitempty" jsonschema:"one recorded month, yyyy-MM; omitted lists them"`
	WorkspaceArg
}

// CostReportSnapshots is a report's recorded months, or the one month asked for.
type CostReportSnapshots struct {
	Months   []costfluent.CostReportMonthSnapshotSummary `json:"months,omitzero"`
	Snapshot *costfluent.CostReportMonthSnapshot         `json:"snapshot,omitempty"`
}

func (h *handlers) getCostReportSQL(ctx context.Context, in CostReportSQLInput) (costfluent.CostReportSQL, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return costfluent.CostReportSQL{}, err
	}
	sql, err := h.client.GetCostReportSQL(ctx, ws, in.CostReportID, in.Dialect)
	if err != nil {
		return costfluent.CostReportSQL{}, err
	}
	return *sql, nil
}

func (h *handlers) getCostReportSnapshots(ctx context.Context, in CostReportSnapshotsInput) (CostReportSnapshots, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return CostReportSnapshots{}, err
	}
	if in.Month != "" {
		snapshot, err := h.client.GetCostReportMonthSnapshot(ctx, ws, in.CostReportID, in.Month)
		if err != nil {
			return CostReportSnapshots{}, err
		}
		return CostReportSnapshots{Snapshot: snapshot}, nil
	}
	list, err := h.client.ListCostReportMonthSnapshots(ctx, ws, in.CostReportID)
	if err != nil {
		return CostReportSnapshots{}, err
	}
	if list == nil {
		list = []costfluent.CostReportMonthSnapshotSummary{}
	}
	return CostReportSnapshots{Months: list}, nil
}

// maxReportBytes is the most bytes get_cost_report_data's answer encodes to. The result travels
// twice, as structured content and as its text fallback, and this keeps both copies within an
// assistant's 25,000-token tool result limit, which a size test pins. It counts bytes rather than
// points because a report's keys are as long as what they name: a resource ARN or an Azure resource
// id outweighs a service name several times over, in every period and in the breakdown of up to 51
// groups and their names that travels whole beside the series.
const maxReportBytes = 31_250

// CostReportResult is what a saved report shows. When it would encode past maxReportBytes, the
// series, comparison, unit cost and forecast keep only their points dated from SeriesFrom on, and
// SeriesOmittedPeriods counts the dates left out. The summary, breakdown and names stay whole, so
// when they alone pass maxReportBytes the answer keeps the latest date only and is larger still.
type CostReportResult struct {
	costfluent.CostReportData
	SeriesOmittedPeriods int    `json:"series_omitted_periods,omitempty"`
	SeriesFrom           string `json:"series_from,omitempty"`
	ConsoleURL           string `json:"console_url,omitempty"`
}

func (h *handlers) getCostReportData(ctx context.Context, in CostReportDataInput) (CostReportResult, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return CostReportResult{}, err
	}
	data, err := h.client.GetCostReportData(ctx, ws, in.CostReportID)
	if err != nil {
		return CostReportResult{}, err
	}
	result, err := trimReportSeries(*data)
	result.ConsoleURL = h.consoleLink("/cost-reports/", in.CostReportID, ws)
	return result, err
}

// The dated parts of a report's data, whose points trimReportSeries counts apart because each part
// is its own JSON array.
const (
	reportSeries = iota
	reportComparison
	reportUnitCost
	reportForecast
	reportParts
)

// pointSize is the bytes one dated point encodes to, and the part of the report it belongs to.
type pointSize struct{ part, bytes int }

// trimReportSeries keeps the most recent dates of data that fit in maxReportBytes beside its
// summary, breakdown and names, at least one, and returns data whole when every date fits. It
// encodes the report without its dated points once and each point once, then adds dates newest
// first, counting the comma before every point but the first of its part. It cuts by date, not by
// position, because a comparison, unit cost or forecast point carries the window date of the period
// it sits beside, so one date floor keeps them aligned. It walks the dates of all four because a
// comparison point can sit on a date the series has no period for: the API emits a period only for
// a day with cost. It keeps the latest dates because a cumulative report's last period is the
// window's running total. It builds new slices and never changes what data points to.
func trimReportSeries(data costfluent.CostReportData) (CostReportResult, error) {
	var enc sizer
	sizes := map[string][]pointSize{}
	measurePoints(&enc, sizes, reportSeries, data.Series, periodDate)
	if data.Comparison != nil {
		measurePoints(&enc, sizes, reportComparison, data.Comparison.Series, comparisonDate)
	}
	if data.UnitCost != nil {
		measurePoints(&enc, sizes, reportUnitCost, data.UnitCost.Series, unitCostDate)
	}
	if data.Forecast != nil {
		measurePoints(&enc, sizes, reportForecast, data.Forecast.Series, forecastDate)
	}
	size := enc.len(CostReportResult{CostReportData: reportKeeping(data, func(string) bool { return false })})
	unmarked := enc.len(CostReportResult{})

	dates := slices.Sorted(maps.Keys(sizes))
	var kept [reportParts]int
	from := len(dates)
	for ; from > 0; from-- {
		n, next := 0, kept
		for _, p := range sizes[dates[from-1]] {
			if next[p.part] > 0 {
				n++
			}
			n += p.bytes
			next[p.part]++
		}
		marker := 0
		if from > 1 {
			marker = enc.len(CostReportResult{SeriesOmittedPeriods: from - 1, SeriesFrom: dates[from-1]}) - unmarked
		}
		if size+n+marker > maxReportBytes && from < len(dates) {
			break
		}
		size, kept = size+n, next
	}
	if enc.err != nil {
		return CostReportResult{}, fmt.Errorf("measuring the report: %w", enc.err)
	}
	if from == 0 {
		return CostReportResult{CostReportData: data}, nil
	}

	// The dates are the API's YYYY-MM-DD, so they order as strings.
	floor := dates[from]
	return CostReportResult{
		CostReportData:       reportKeeping(data, func(date string) bool { return date >= floor }),
		SeriesOmittedPeriods: from,
		SeriesFrom:           floor,
	}, nil
}

func periodDate(p costfluent.CostReportPeriod) string              { return p.Date }
func comparisonDate(p costfluent.CostReportComparisonPoint) string { return p.Date }
func unitCostDate(p costfluent.CostReportUnitCostPoint) string     { return p.Date }
func forecastDate(p costfluent.CostReportForecastPoint) string     { return p.Date }

// sizer measures the bytes values encode to as JSON, as the MCP SDK encodes a tool's result, and
// keeps the first error, which trimReportSeries checks once after its last measure. Only a NaN or an
// infinite float fails to encode, and a report carries floats only in its summary and breakdown.
type sizer struct{ err error }

func (s *sizer) len(v any) int {
	b, err := json.Marshal(v)
	if s.err == nil {
		s.err = err
	}
	return len(b)
}

// measurePoints adds the encoded size of each point of s, which belongs to part, to sizes under the
// point's date.
func measurePoints[T any](enc *sizer, sizes map[string][]pointSize, part int, s []T, date func(T) string) {
	for _, p := range s {
		sizes[date(p)] = append(sizes[date(p)], pointSize{part, enc.len(p)})
	}
}

// reportKeeping is data with only the series, comparison, unit cost and forecast points whose date
// keep accepts.
func reportKeeping(data costfluent.CostReportData, keep func(date string) bool) costfluent.CostReportData {
	data.Series = keepDated(data.Series, periodDate, keep)
	if data.Comparison != nil {
		c := *data.Comparison
		c.Series = keepDated(c.Series, comparisonDate, keep)
		data.Comparison = &c
	}
	if data.UnitCost != nil {
		u := *data.UnitCost
		u.Series = keepDated(u.Series, unitCostDate, keep)
		data.UnitCost = &u
	}
	if data.Forecast != nil {
		f := *data.Forecast
		f.Series = keepDated(f.Series, forecastDate, keep)
		data.Forecast = &f
	}
	return data
}

// keepDated is the points of s whose date keep accepts, in their order, in a new slice. A nil s
// stays nil, so the report without its points encodes its parts as the whole report does, which
// trimReportSeries's count of bytes rests on.
func keepDated[T any](s []T, date func(T) string, keep func(string) bool) []T {
	if s == nil {
		return nil
	}
	out := make([]T, 0, len(s))
	for _, p := range s {
		if keep(date(p)) {
			out = append(out, p)
		}
	}
	return out
}

type ListAnnotationsInput struct {
	WorkspaceArg
	CostReportID string `json:"cost_report_id,omitempty" jsonschema:"only the annotations standing on this saved report, as list_cost_reports names it"`
	Dates
	IncludeResolved bool     `json:"include_resolved,omitempty" jsonschema:"true to list resolved annotations too; open ones only when omitted"`
	Text            string   `json:"text,omitempty" jsonschema:"only annotations whose text or firing's name holds this"`
	Sources         []string `json:"sources,omitempty" jsonschema:"manual, budgetAlert or costAlert"`
	Categories      []string `json:"categories,omitempty" jsonschema:"business, technical or provider"`
	Tags            []string `json:"tags,omitempty" jsonschema:"only notes carrying any of these tags"`
	PageArg
}

func (h *handlers) listAnnotations(ctx context.Context, in ListAnnotationsInput) (Page[costfluent.Annotation], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.Annotation]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListAnnotations(ctx, ws, &costfluent.ListAnnotationsOptions{
		CostReportID: in.CostReportID, StartDate: in.StartDate, EndDate: in.EndDate, IncludeResolved: in.IncludeResolved,
		Text: in.Text, Sources: in.Sources, Categories: in.Categories, Tags: in.Tags,
		PageOptions: costfluent.PageOptions{Page: page, Limit: pageSize},
	})
	if err != nil {
		return Page[costfluent.Annotation]{}, err
	}
	return pageOf(resp, page), nil
}

type ListChangeEventsInput struct {
	WorkspaceArg
	RequiredDates
	PageArg
}

func (h *handlers) listChangeEvents(ctx context.Context, in ListChangeEventsInput) (Page[costfluent.ChangeEvent], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.ChangeEvent]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListChangeEvents(ctx, ws, &costfluent.ListChangeEventsOptions{
		StartDate: in.StartDate, EndDate: in.EndDate,
		PageOptions: costfluent.PageOptions{Page: page, Limit: pageSize},
	})
	if err != nil {
		return Page[costfluent.ChangeEvent]{}, err
	}
	return pageOf(resp, page), nil
}

type ListEventsInput struct {
	Type        string `json:"type,omitempty" jsonschema:"only this event type, such as budget_alert"`
	WorkspaceID string `json:"in_workspace_id,omitempty" jsonschema:"only this workspace's events"`
	From        string `json:"from,omitempty" jsonschema:"the first instant, included, RFC 3339"`
	To          string `json:"to,omitempty" jsonschema:"the first instant left out, RFC 3339"`
	PageArg
}

func (h *handlers) listEvents(ctx context.Context, in ListEventsInput) (Page[costfluent.Event], error) {
	from, err := instant("from", in.From)
	if err != nil {
		return Page[costfluent.Event]{}, err
	}
	to, err := instant("to", in.To)
	if err != nil {
		return Page[costfluent.Event]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListEvents(ctx, &costfluent.ListEventsOptions{
		Type: in.Type, WorkspaceID: in.WorkspaceID, From: from, To: to,
		PageOptions: costfluent.PageOptions{Page: page, Limit: pageSize},
	})
	if err != nil {
		return Page[costfluent.Event]{}, err
	}
	return pageOf(resp, page), nil
}

// instant reads an optional RFC 3339 argument; empty is the zero time, which sends no bound.
func instant(name, value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s must be an RFC 3339 instant, such as 2026-11-20T12:00:00Z", name)
	}
	return parsed, nil
}

type ListBudgetsInput struct {
	WorkspaceArg
	PageArg
}

func (h *handlers) listBudgets(ctx context.Context, in ListBudgetsInput) (Page[costfluent.Budget], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.Budget]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListBudgets(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[costfluent.Budget]{}, err
	}
	return pageOf(resp, page), nil
}

type BudgetGridInput struct {
	BudgetID  string `json:"budget_id" jsonschema:"the budget's ID, as list_budgets names it"`
	From      string `json:"from,omitempty" jsonschema:"a day, YYYY-MM-DD, in the first period; omitted is six periods back"`
	Periods   int    `json:"periods,omitempty" jsonschema:"periods to show, 1 to 12; omitted is 12"`
	VersionID string `json:"version_id,omitempty" jsonschema:"a saved version's ID, as list_budgets names it; omitted is the live amounts"`
	WorkspaceArg
}

// getBudgetGrid reads the grid of a budget of the workspace. The grid route names the budget alone,
// so the budget is first found in the workspace's list: a call answers for the workspace it names,
// as every other workspace tool does.
func (h *handlers) getBudgetGrid(ctx context.Context, in BudgetGridInput) (costfluent.BudgetGrid, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return costfluent.BudgetGrid{}, err
	}
	for page := 1; ; page++ {
		resp, err := h.client.ListBudgets(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize})
		if err != nil {
			return costfluent.BudgetGrid{}, err
		}
		if slices.ContainsFunc(resp.Data, func(b costfluent.Budget) bool { return b.ID == in.BudgetID }) {
			break
		}
		if !resp.Links.HasNextPage() || len(resp.Data) == 0 {
			return costfluent.BudgetGrid{}, fmt.Errorf("budget %s is not in workspace %s; list_budgets names its budgets", in.BudgetID, ws)
		}
	}
	grid, err := h.client.GetBudgetGrid(ctx, in.BudgetID, &costfluent.BudgetGridOptions{
		StartDate: in.From, Periods: in.Periods, VersionID: in.VersionID,
	})
	if err != nil {
		return costfluent.BudgetGrid{}, err
	}
	return *grid, nil
}

// anomalySeverities are the severities the API stores. It matches one case-insensitively and
// answers any other value with an empty page, which an assistant reports as no anomalies, so the
// tool refuses an unknown severity before it calls the API.
var anomalySeverities = []string{"low", "medium", "high", "critical"}

var errUnknownSeverity = errors.New("severity must be one of " + strings.Join(anomalySeverities, ", ") +
	", in any case; omit it for every severity")

type ListAnomaliesInput struct {
	Dates
	Severity           string `json:"severity,omitempty" jsonschema:"only anomalies of this severity: low, medium, high, critical, in any case"`
	CloudAccountID     string `json:"cloud_account_id,omitempty" jsonschema:"only anomalies read through this connection: its id (prv_...), an anomaly's or commitment's providerId, not the cloud provider's account number"`
	UnacknowledgedOnly bool   `json:"unacknowledged_only,omitempty" jsonschema:"true for open anomalies only"`
	PageArg
}

func (h *handlers) listAnomalies(ctx context.Context, in ListAnomaliesInput) (Page[costfluent.Anomaly], error) {
	if in.Severity != "" && !slices.ContainsFunc(anomalySeverities, func(s string) bool { return strings.EqualFold(s, in.Severity) }) {
		return Page[costfluent.Anomaly]{}, errUnknownSeverity
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListAnomalies(ctx, &costfluent.ListAnomaliesOptions{
		CloudAccountID: in.CloudAccountID, Severity: in.Severity, UnacknowledgedOnly: in.UnacknowledgedOnly,
		StartDate: in.StartDate, EndDate: in.EndDate, PageOptions: costfluent.PageOptions{Page: page, Limit: pageSize},
	})
	if err != nil {
		return Page[costfluent.Anomaly]{}, err
	}
	return pageOf(resp, page), nil
}

// The tools below pass their enum arguments (tab, source, kind, sort, status, granularity, level)
// to the API as given and return its refusal: the API answers a value it does not know with a 400
// naming the values it takes, unlike the anomaly severity above, so a check here would only go
// stale as the API learns new values.

type ListSavingsItemsInput struct {
	WorkspaceArg
	SavingsItemID        string `json:"savings_item_id,omitempty" jsonschema:"only this finding, read by its ID; the filters, sort and page do not apply"`
	Tab                  string `json:"tab,omitempty" jsonschema:"only one tab of the queue: toReview, inProgress, verified or closed; every status when omitted"`
	Source               string `json:"source,omitempty" jsonschema:"only findings from this source, such as operator, curated, billingAnalysis, kubernetesAnalysis, awsCostOptimizationHub, awsCostExplorer, azureAdvisor, azureResourceGraph, gcpRecommender or gcpClusterRecommender"`
	Kind                 string `json:"kind,omitempty" jsonschema:"only findings of this kind, such as rightsizing, idle, generational, storage, commitmentPurchase, extendedSupport, pricingTier, dataTransfer or other"`
	CloudAccountID       string `json:"cloud_account_id,omitempty" jsonschema:"only findings read through this connection: its id (prv_...), an anomaly's or commitment's providerId, not the cloud provider's account number"`
	CostEstimateID       string `json:"cost_estimate_id,omitempty" jsonschema:"only findings on the resources of this cost estimate (est_...), whose resource equals, ignoring case, an id the estimate's resources were posted or applied with; another workspace's or an unknown estimate matches none"`
	MinimumMonthlySaving string `json:"minimum_monthly_saving,omitempty" jsonschema:"only findings estimated to save at least this much a month, a decimal in each finding's own currency"`
	Sort                 string `json:"sort,omitempty" jsonschema:"newest (the default) or largestSaving"`
	PageArg
}

func (h *handlers) listSavingsItems(ctx context.Context, in ListSavingsItemsInput) (Page[costfluent.SavingsItem], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.SavingsItem]{}, err
	}
	if in.SavingsItemID != "" {
		item, err := h.client.GetSavingsItem(ctx, ws, in.SavingsItemID)
		if err != nil {
			return Page[costfluent.SavingsItem]{}, err
		}
		return Page[costfluent.SavingsItem]{Items: []costfluent.SavingsItem{*item}}, nil
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListSavingsItems(ctx, ws, &costfluent.ListSavingsItemsOptions{
		Tab: in.Tab, Source: in.Source, Kind: in.Kind, CloudAccountID: in.CloudAccountID,
		CostEstimateID: in.CostEstimateID, MinimumMonthlySaving: in.MinimumMonthlySaving, Sort: in.Sort, PageOptions: costfluent.PageOptions{Page: page, Limit: pageSize},
	})
	if err != nil {
		return Page[costfluent.SavingsItem]{}, err
	}
	return pageOf(resp, page), nil
}

type ListCommitmentsInput struct {
	WorkspaceArg
	Provider      string `json:"provider,omitempty" jsonschema:"only commitments held through this provider, such as aws, azure or gcp"`
	Status        string `json:"status,omitempty" jsonschema:"only commitments in this state: active, expiring, expired or unknown (no end stated)"`
	Type          string `json:"type,omitempty" jsonschema:"only this type, in the provider's word: ReservedInstance, SavingsPlan or CommittedUseDiscount"`
	Service       string `json:"service,omitempty" jsonschema:"only commitments for this service, as the provider names it"`
	Account       string `json:"account,omitempty" jsonschema:"only commitments held in this provider account"`
	Region        string `json:"region,omitempty" jsonschema:"only commitments in this region"`
	TermYears     int    `json:"term_years,omitempty" jsonschema:"only commitments of this term in years: 1, 3 or 5"`
	PaymentOption string `json:"payment_option,omitempty" jsonschema:"only commitments paid this way: All Upfront, Partial Upfront or No Upfront"`
	PageArg
}

func (h *handlers) listCommitments(ctx context.Context, in ListCommitmentsInput) (Page[costfluent.Commitment], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.Commitment]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListCommitments(ctx, ws, &costfluent.ListCommitmentsOptions{
		Provider: in.Provider, Status: in.Status, Type: in.Type, Service: in.Service, Account: in.Account,
		Region: in.Region, TermYears: in.TermYears, PaymentOption: in.PaymentOption,
		PageOptions: costfluent.PageOptions{Page: page, Limit: pageSize},
	})
	if err != nil {
		return Page[costfluent.Commitment]{}, err
	}
	return pageOf(resp, page), nil
}

// defaultCoverageBin is the bin get_commitment_coverage asks for when the caller names none. The
// API's default is a day, and a daily series over a long range outgrows an assistant's context.
const defaultCoverageBin = "month"

type CommitmentCoverageInput struct {
	RequiredDates
	WorkspaceArg
	Granularity string `json:"granularity,omitempty" jsonschema:"the period of each bin: day, week, month or quarter; month when omitted"`
	FilterArg
}

func (h *handlers) getCommitmentCoverage(ctx context.Context, in CommitmentCoverageInput) (*costfluent.CommitmentCoverage, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	bin := in.Granularity
	if bin == "" {
		bin = defaultCoverageBin
	}
	return h.client.GetCommitmentCoverage(ctx, ws, &costfluent.CommitmentCoverageOptions{
		StartDate: in.StartDate, EndDate: in.EndDate, Granularity: bin, Filter: in.Filter,
	})
}

type KubernetesEfficiencyInput struct {
	RequiredDates
	Level string `json:"level" jsonschema:"what each row is: cluster, namespace or workload"`
	WorkspaceArg
	FilterArg
}

func (h *handlers) getKubernetesEfficiency(ctx context.Context, in KubernetesEfficiencyInput) (*costfluent.KubernetesEfficiency, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.GetKubernetesEfficiency(ctx, ws, &costfluent.KubernetesEfficiencyOptions{
		StartDate: in.StartDate, EndDate: in.EndDate, Level: in.Level, Filter: in.Filter,
	})
}

type ListBigQueryJobsInput struct {
	RequiredDates
	WorkspaceArg
	LabelKey string `json:"label_key,omitempty" jsonschema:"one row per value of this job label, such as dbt's node_id"`
	Sort     string `json:"sort,omitempty" jsonschema:"highest first: cost, the default, or intensity, slot-hours per TiB billed"`
}

func (h *handlers) listBigQueryJobs(ctx context.Context, in ListBigQueryJobsInput) (*costfluent.BigQueryJobList, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.ListBigQueryJobs(ctx, ws, &costfluent.ListBigQueryJobsOptions{
		StartDate: in.StartDate, EndDate: in.EndDate, LabelKey: in.LabelKey, Sort: in.Sort,
	})
}

type GetBigQueryJobInput struct {
	Project  string `json:"project" jsonschema:"the job's project"`
	Location string `json:"location" jsonschema:"the job's location"`
	JobID    string `json:"job_id" jsonschema:"the job's jobId"`
	WorkspaceArg
}

func (h *handlers) getBigQueryJob(ctx context.Context, in GetBigQueryJobInput) (*costfluent.BigQueryJobDetails, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.GetBigQueryJob(ctx, ws, in.Project, in.Location, in.JobID)
}

// consoleLink is where the console opens a workspace's object at path, or empty when the API names
// no console. The console opens the workspace ws names, as the links in delivered reports do.
func (h *handlers) consoleLink(path, id, ws string) string {
	if h.me.ConsoleURL == "" {
		return ""
	}
	return h.me.ConsoleURL + path + url.PathEscape(id) + "?ws=" + url.QueryEscape(ws)
}

type CostSummaryInput struct {
	DateRange
	WorkspaceArg
	FilterArg
}

func (h *handlers) getCostSummary(ctx context.Context, in CostSummaryInput) (costfluent.CostSummary, error) {
	interval := in.DateInterval
	if interval == customInterval {
		if in.StartDate == "" || in.EndDate == "" {
			return costfluent.CostSummary{}, errCustomNeedsDates
		}
		interval = ""
	}
	summary, err := h.client.GetCostSummary(ctx, &costfluent.CostFilterOptions{
		StartDate: in.StartDate, EndDate: in.EndDate, DateInterval: interval, WorkspaceID: in.WorkspaceID, Filter: in.Filter,
	})
	if err != nil {
		return costfluent.CostSummary{}, err
	}
	return *summary, nil
}

type TranslateCostFilterInput struct {
	CostFilter string `json:"cost_filter" jsonschema:"the filter, as CQL text or its JSON document"`
}

func (h *handlers) translateCostFilter(ctx context.Context, in TranslateCostFilterInput) (costfluent.CostFilterTranslation, error) {
	translation, err := h.client.TranslateCostFilter(ctx, in.CostFilter)
	if err != nil {
		return costfluent.CostFilterTranslation{}, err
	}
	return *translation, nil
}

func (h *handlers) listSegments(ctx context.Context, in WorkspacePageInput) (Page[costfluent.Segment], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.Segment]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListSegmentsPage(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[costfluent.Segment]{}, err
	}
	return pageOf(resp, page), nil
}

func (h *handlers) listAllocationRules(ctx context.Context, in WorkspacePageInput) (Page[costfluent.AllocationRule], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.AllocationRule]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListAllocationRulesPage(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[costfluent.AllocationRule]{}, err
	}
	return pageOf(resp, page), nil
}

type ListAllocationLookupsInput struct {
	WorkspaceArg
	LookupID string `json:"lookup_id,omitempty" jsonschema:"only this table, read by its ID with its entries; page does not apply"`
	PageArg
}

// maxLookupEntries is the most entries of one table an answer carries, as many as the API's
// Kubernetes read has rows: a table holds up to 10,000, which no assistant reads in one answer.
const maxLookupEntries = 500

// AllocationLookups is a page of lookup tables without their entries, or one table with its first
// maxLookupEntries. EntriesTruncated says more were left out, of the table's own entryCount.
type AllocationLookups struct {
	Page[costfluent.AllocationLookup]
	EntriesTruncated bool `json:"entries_truncated,omitempty"`
}

func (h *handlers) listAllocationLookups(ctx context.Context, in ListAllocationLookupsInput) (AllocationLookups, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return AllocationLookups{}, err
	}
	if in.LookupID != "" {
		lookup, err := h.client.GetAllocationLookup(ctx, ws, in.LookupID)
		if err != nil {
			return AllocationLookups{}, err
		}
		truncated := len(lookup.Entries) > maxLookupEntries
		if truncated {
			lookup.Entries = lookup.Entries[:maxLookupEntries]
		}
		return AllocationLookups{Page: Page[costfluent.AllocationLookup]{Items: []costfluent.AllocationLookup{*lookup}}, EntriesTruncated: truncated}, nil
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListAllocationLookupsPage(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return AllocationLookups{}, err
	}
	return AllocationLookups{Page: pageOf(resp, page)}, nil
}

// allocationCostBases are the cost bases allocation coverage reads; the API takes any string and
// answers another with ActualCost's figures labelled as that string, so the tool refuses it first.
var allocationCostBases = []string{"ActualCost", "AmortizedCost"}

type AllocationCoverageInput struct {
	RequiredDates
	CostBasis string `json:"cost_basis,omitempty" jsonschema:"ActualCost (the default) or AmortizedCost"`
	WorkspaceArg
}

func (h *handlers) getAllocationCoverage(ctx context.Context, in AllocationCoverageInput) (costfluent.AllocationCoverage, error) {
	if in.CostBasis != "" && !slices.Contains(allocationCostBases, in.CostBasis) {
		return costfluent.AllocationCoverage{}, errors.New("cost_basis must be ActualCost or AmortizedCost")
	}
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return costfluent.AllocationCoverage{}, err
	}
	coverage, err := h.client.GetAllocationCoverage(ctx, ws, in.StartDate, in.EndDate, in.CostBasis)
	if err != nil {
		return costfluent.AllocationCoverage{}, err
	}
	return *coverage, nil
}

type PreviewAllocationRuleInput struct {
	RequiredDates
	Filter    string `json:"filter" jsonschema:"a cost filter (CQL), such as costs.provider = 'aws' AND costs.service = 'AmazonEC2'"`
	SegmentID string `json:"segment_id" jsonschema:"the segment it allocates them to, as list_segments names it"`
	Priority  *int   `json:"priority,omitempty" jsonschema:"its place among the saved rules, lower first; 100 when omitted"`
	RuleID    string `json:"rule_id,omitempty" jsonschema:"the saved rule this edits, previewed in its place"`
	WorkspaceArg
}

// AllocationRulePreviews is what a candidate rule would move, one entry per billing currency.
type AllocationRulePreviews struct {
	Currencies []costfluent.AllocationRulePreview `json:"currencies"`
}

func (h *handlers) previewAllocationRule(ctx context.Context, in PreviewAllocationRuleInput) (AllocationRulePreviews, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return AllocationRulePreviews{}, err
	}
	previews, err := h.client.PreviewAllocationRule(ctx, &costfluent.PreviewAllocationRuleInput{
		WorkspaceID: ws, StartDate: in.StartDate, EndDate: in.EndDate, Filter: in.Filter, SegmentID: in.SegmentID, Priority: in.Priority,
		RuleID: in.RuleID,
	})
	if err != nil {
		return AllocationRulePreviews{}, err
	}
	return AllocationRulePreviews{Currencies: previews}, nil
}

// TraceCostLineInput is one cost line typed by hand, each dimension optional, and what to trace it
// against.
type TraceCostLineInput struct {
	Provider           string        `json:"provider,omitempty" jsonschema:"the provider key, such as aws, azure or gcp"`
	BillingAccount     string        `json:"billing_account,omitempty" jsonschema:"the billing account ID"`
	SubAccount         string        `json:"sub_account,omitempty" jsonschema:"the account, subscription or project ID"`
	ServiceName        string        `json:"service_name,omitempty" jsonschema:"the service, such as Amazon EC2"`
	ServiceCategory    string        `json:"service_category,omitempty" jsonschema:"the FOCUS service category, such as Compute"`
	Region             string        `json:"region,omitempty" jsonschema:"the region ID, such as eu-central-1"`
	ResourceGroup      string        `json:"resource_group,omitempty" jsonschema:"the Azure resource group"`
	Cluster            string        `json:"cluster,omitempty" jsonschema:"the Kubernetes cluster, typed here rather than as a tag"`
	Namespace          string        `json:"namespace,omitempty" jsonschema:"the Kubernetes namespace, typed here rather than as a tag"`
	ChargeCategory     string        `json:"charge_category,omitempty" jsonschema:"the FOCUS charge category, such as Usage"`
	ChargeDate         string        `json:"charge_date,omitempty" jsonschema:"the day the line was charged, YYYY-MM-DD"`
	UsageUnit          string        `json:"usage_unit,omitempty" jsonschema:"the unit the line's usage is measured in, such as Hours, which a pool split by a usage metric matched on usage unit reads"`
	Tags               []TraceTagArg `json:"tags,omitempty" jsonschema:"the line's tags, at most 50, each key once"`
	DraftVirtualTagID  string        `json:"draft_virtual_tag_id,omitempty" jsonschema:"a virtual tag whose saved draft to trace too, as list_virtual_tags names it"`
	CandidateFilter    string        `json:"candidate_filter,omitempty" jsonschema:"an unsaved allocation rule's cost filter (CQL), such as costs.service = 'Amazon EC2', tried against the saved rules; needs candidate_segment_id and candidate_priority"`
	CandidateSegmentID string        `json:"candidate_segment_id,omitempty" jsonschema:"the segment the unsaved rule gives a line to, as list_segments names it"`
	CandidatePriority  *int          `json:"candidate_priority,omitempty" jsonschema:"the unsaved rule's place among the saved rules, lower first"`
	WorkspaceArg
}

// TraceTagArg is one tag on a typed cost line.
type TraceTagArg struct {
	Key   string `json:"key" jsonschema:"the tag key"`
	Value string `json:"value" jsonschema:"the tag value"`
}

// errCandidateIncomplete refuses an unsaved rule named in part, before the API is asked.
var errCandidateIncomplete = errors.New("candidate_filter, candidate_segment_id and candidate_priority name an unsaved rule together: give all three or none")

func (h *handlers) traceCostLine(ctx context.Context, in TraceCostLineInput) (costfluent.CostLineTrace, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return costfluent.CostLineTrace{}, err
	}
	row := costfluent.TraceCostLineRow{
		Provider: costfluent.ProviderKey(in.Provider), BillingAccount: in.BillingAccount, SubAccount: in.SubAccount,
		ServiceName: in.ServiceName, ServiceCategory: in.ServiceCategory, Region: in.Region, ResourceGroup: in.ResourceGroup,
		Cluster: in.Cluster, Namespace: in.Namespace, ChargeCategory: in.ChargeCategory, ChargeDate: in.ChargeDate,
		UsageUnit: in.UsageUnit,
	}
	for _, tag := range in.Tags {
		row.Tags = append(row.Tags, costfluent.TraceCostLineTag{Key: tag.Key, Value: tag.Value})
	}
	input := &costfluent.TraceCostLineInput{WorkspaceID: ws, Row: row, DraftVirtualTagID: in.DraftVirtualTagID}
	switch named := in.CandidateFilter != "" || in.CandidateSegmentID != "" || in.CandidatePriority != nil; {
	case named && (in.CandidateFilter == "" || in.CandidateSegmentID == "" || in.CandidatePriority == nil):
		return costfluent.CostLineTrace{}, errCandidateIncomplete
	case named:
		input.CandidateRule = &costfluent.TraceCandidateRule{Filter: in.CandidateFilter, SegmentID: in.CandidateSegmentID, Priority: *in.CandidatePriority}
	}
	trace, err := h.client.TraceCostLine(ctx, input)
	if err != nil {
		return costfluent.CostLineTrace{}, err
	}
	return *trace, nil
}

// VirtualTagDefinition is a virtual tag's key and the branches that derive its value, as a preview,
// a create or an update takes them.
type VirtualTagDefinition struct {
	Key              string                `json:"key" jsonschema:"the tag key reports group by"`
	CollapsedTagKeys []string              `json:"collapsed_tag_keys,omitempty" jsonschema:"provider tag keys read first, in order, such as team and Team"`
	Rules            []VirtualTagRuleArg   `json:"rules,omitempty" jsonschema:"tried in order after the keys: the first whose filter matches gives its value"`
	ValueMap         []VirtualTagSpellings `json:"value_map,omitempty" jsonschema:"spellings, compared without case, read as one value"`
}

// VirtualTagRuleArg gives Value to every cost its filter matches.
type VirtualTagRuleArg struct {
	Value  string `json:"value" jsonschema:"the value it gives"`
	Filter string `json:"filter" jsonschema:"a cost filter (CQL), such as costs.provider = 'aws' AND costs.service = 'AmazonEC2'"`
}

// VirtualTagSpellings reads each spelling as Value.
type VirtualTagSpellings struct {
	Spellings []string `json:"spellings" jsonschema:"the spellings"`
	Value     string   `json:"value" jsonschema:"the value they read as"`
}

func (d VirtualTagDefinition) rules() []costfluent.VirtualTagRule {
	rules := make([]costfluent.VirtualTagRule, 0, len(d.Rules))
	for _, r := range d.Rules {
		rules = append(rules, costfluent.VirtualTagRule{Value: r.Value, Filter: r.Filter})
	}
	return rules
}

func (d VirtualTagDefinition) valueMap() []costfluent.VirtualTagValueMapping {
	mappings := make([]costfluent.VirtualTagValueMapping, 0, len(d.ValueMap))
	for _, m := range d.ValueMap {
		mappings = append(mappings, costfluent.VirtualTagValueMapping{Spellings: m.Spellings, Value: m.Value})
	}
	return mappings
}

type PreviewVirtualTagInput struct {
	VirtualTagDefinition
	Dates
	WorkspaceArg
}

func (h *handlers) previewVirtualTag(ctx context.Context, in PreviewVirtualTagInput) (*costfluent.VirtualTagPreview, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	keys := in.CollapsedTagKeys
	if keys == nil {
		keys = []string{}
	}
	return h.client.PreviewVirtualTag(ctx, &costfluent.PreviewVirtualTagInput{
		WorkspaceID: ws, Key: in.Key, CollapsedTagKeys: keys, Rules: in.rules(), ValueMap: in.valueMap(),
		StartDate: optional(in.StartDate), EndDate: optional(in.EndDate),
	})
}

type ListVirtualTagsInput struct {
	WorkspaceArg
	VirtualTagID string `json:"virtual_tag_id,omitempty" jsonschema:"only this virtual tag, read by its ID; page does not apply"`
	PageArg
}

func (h *handlers) listVirtualTags(ctx context.Context, in ListVirtualTagsInput) (Page[costfluent.VirtualTag], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.VirtualTag]{}, err
	}
	if in.VirtualTagID != "" {
		tag, err := h.client.GetVirtualTag(ctx, ws, in.VirtualTagID)
		if err != nil {
			return Page[costfluent.VirtualTag]{}, err
		}
		return Page[costfluent.VirtualTag]{Items: []costfluent.VirtualTag{*tag}}, nil
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListVirtualTags(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[costfluent.VirtualTag]{}, err
	}
	return pageOf(resp, page), nil
}

type ListCostAlertsInput struct {
	WorkspaceArg
	CostAlertID string `json:"cost_alert_id,omitempty" jsonschema:"only this cost alert, read by its ID; archived and page do not apply"`
	Archived    bool   `json:"archived,omitempty" jsonschema:"true for the archived alerts alone"`
	PageArg
}

func (h *handlers) listCostAlerts(ctx context.Context, in ListCostAlertsInput) (Page[costfluent.CostAlert], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.CostAlert]{}, err
	}
	if in.CostAlertID != "" {
		alert, err := h.client.GetCostAlert(ctx, ws, in.CostAlertID)
		if err != nil {
			return Page[costfluent.CostAlert]{}, err
		}
		return Page[costfluent.CostAlert]{Items: []costfluent.CostAlert{*alert}}, nil
	}
	page := pageOrFirst(in.Page)
	list := h.client.ListCostAlerts
	if in.Archived {
		list = h.client.ListArchivedCostAlerts
	}
	resp, err := list(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[costfluent.CostAlert]{}, err
	}
	return pageOf(resp, page), nil
}

// LinkedDashboard is a dashboard and where the console opens it.
type LinkedDashboard struct {
	costfluent.Dashboard
	ConsoleURL string `json:"console_url,omitempty"`
}

type ListDashboardsInput struct {
	WorkspaceArg
	DashboardID string `json:"dashboard_id,omitempty" jsonschema:"only this dashboard, read by its ID; page does not apply"`
	PageArg
}

func (h *handlers) listDashboards(ctx context.Context, in ListDashboardsInput) (Page[LinkedDashboard], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[LinkedDashboard]{}, err
	}
	link := func(d costfluent.Dashboard) LinkedDashboard {
		return LinkedDashboard{Dashboard: d, ConsoleURL: h.consoleLink("/dashboards/", d.ID, ws)}
	}
	if in.DashboardID != "" {
		dashboard, err := h.client.GetDashboard(ctx, ws, in.DashboardID)
		if err != nil {
			return Page[LinkedDashboard]{}, err
		}
		return Page[LinkedDashboard]{Items: []LinkedDashboard{link(*dashboard)}}, nil
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListDashboards(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[LinkedDashboard]{}, err
	}
	p := pageOf(resp, page)
	out := Page[LinkedDashboard]{Items: make([]LinkedDashboard, 0, len(p.Items)), NextPage: p.NextPage}
	for _, d := range p.Items {
		out.Items = append(out.Items, link(d))
	}
	return out, nil
}

type ListCostReportSubscriptionsInput struct {
	WorkspaceArg
	CostReportID string `json:"cost_report_id,omitempty" jsonschema:"only the subscriptions of this saved report"`
	PageArg
}

func (h *handlers) listCostReportSubscriptions(ctx context.Context, in ListCostReportSubscriptionsInput) (Page[costfluent.CostReportSubscription], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.CostReportSubscription]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListCostReportSubscriptions(ctx, ws, in.CostReportID, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[costfluent.CostReportSubscription]{}, err
	}
	return pageOf(resp, page), nil
}

// DeliveryChannel is a notification channel as an assistant reads it: its config, which holds a
// webhook's address and can hold a signing secret, is never part of it.
type DeliveryChannel struct {
	ID        string `json:"id"`
	Key       string `json:"key"`
	Name      string `json:"name"`
	IsEnabled bool   `json:"isEnabled"`
}

type DeliveryChannelsInput struct {
	PageArg
}

func (h *handlers) listDeliveryChannels(ctx context.Context, in DeliveryChannelsInput) (Page[DeliveryChannel], error) {
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListApps(ctx, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[DeliveryChannel]{}, err
	}
	apps := pageOf(resp, page)
	channels := Page[DeliveryChannel]{Items: make([]DeliveryChannel, 0, len(apps.Items)), NextPage: apps.NextPage}
	for _, a := range apps.Items {
		channels.Items = append(channels.Items, DeliveryChannel{ID: a.ID, Key: a.Key, Name: a.Name, IsEnabled: a.IsEnabled})
	}
	return channels, nil
}

// TeamSummary is what an assistant reads of a team: never its members, whom GetTeam would name.
type TeamSummary struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	MemberCount  int    `json:"memberCount"`
	IsSystemTeam bool   `json:"isSystemTeam"`
}

type TeamsInput struct {
	PageArg
}

func (h *handlers) listTeams(ctx context.Context, in TeamsInput) (Page[TeamSummary], error) {
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListTeams(ctx, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[TeamSummary]{}, err
	}
	listed := pageOf(resp, page)
	teams := Page[TeamSummary]{Items: make([]TeamSummary, 0, len(listed.Items)), NextPage: listed.NextPage}
	for _, team := range listed.Items {
		teams.Items = append(teams.Items, TeamSummary{ID: team.ID, Name: team.Name, MemberCount: team.MemberCount, IsSystemTeam: team.IsSystemTeam})
	}
	return teams, nil
}

type PreviewCostAlertInput struct {
	WorkspaceArg
	Name             string   `json:"name,omitempty" jsonschema:"the name the message shows"`
	ThresholdType    string   `json:"threshold_type" jsonschema:"absolute, percentageIncrease, budgetPercentage, unitCostAbove or condition"`
	ThresholdValue   string   `json:"threshold_value" jsonschema:"a decimal: an amount or a percent"`
	ComparisonPeriod string   `json:"comparison_period,omitempty" jsonschema:"previousDay, previousWeek, previousMonth, sameDayLastMonth or previousQuarter"`
	MinimumAmount    string   `json:"minimum_amount,omitempty" jsonschema:"the smallest increase a percent change must reach, a decimal"`
	ProviderIDs      []string `json:"provider_ids,omitempty" jsonschema:"the connections (prv_...) watched; every one when omitted"`
	FilterArg
	SavedFilterArg
	CostAlertConditionArgs
	GroupingArgs
	Severity string `json:"severity,omitempty" jsonschema:"info, warning or critical"`
	Amount   string `json:"amount,omitempty" jsonschema:"billed, effective, list or contracted cost; amountUnstated names providers left out"`
	UnitCostArgs
	Days       *int   `json:"days,omitempty" jsonschema:"settled days replayed, 1 to 90"`
	MessageDay string `json:"message_day,omitempty" jsonschema:"the replayed day whose message to show, YYYY-MM-DD; it must notify"`
	AppKey     string `json:"app_key,omitempty" jsonschema:"the channel kind the message is shown for: email, slack or teams"`
}

func (h *handlers) previewCostAlert(ctx context.Context, in PreviewCostAlertInput) (*costfluent.CostAlertPreview, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	grouping, err := alertGrouping(in.GroupBy)
	if err != nil {
		return nil, err
	}
	labels, err := in.labelFilter()
	if err != nil {
		return nil, err
	}
	return h.client.PreviewCostAlert(ctx, &costfluent.PreviewCostAlertInput{
		WorkspaceID: ws, ThresholdType: in.ThresholdType, ThresholdValue: costfluent.Decimal(in.ThresholdValue),
		ComparisonPeriod: optional(in.ComparisonPeriod), MinimumAmount: optionalDecimal(in.MinimumAmount),
		ProviderIDs: in.ProviderIDs, Filter: optional(in.Filter), SavedFilterID: optional(in.SavedFilterID), Days: in.Days,
		Condition: in.condition(), GroupBy: grouping, Severity: optional(in.Severity), Name: optional(in.Name),
		UnitCostMetricID: optional(in.UnitCostMetricID), UnitCostLabelFilter: labels, UnitCostScale: in.UnitCostScale,
		MessageDay: optional(in.MessageDay), AppKey: optional(in.AppKey), Amount: optional(in.Amount),
	})
}

type WorkspacePageInput struct {
	WorkspaceArg
	PageArg
}

func (h *handlers) listSavedFilters(ctx context.Context, in WorkspacePageInput) (Page[costfluent.SavedFilter], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.SavedFilter]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListSavedFilters(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[costfluent.SavedFilter]{}, err
	}
	return pageOf(resp, page), nil
}

func (h *handlers) listConnections(ctx context.Context, in PageArg) (Page[costfluent.Provider], error) {
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListProviders(ctx, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[costfluent.Provider]{}, err
	}
	return pageOf(resp, page), nil
}

type CollectionStatusInput struct {
	ConnectionID string `json:"connection_id,omitempty" jsonschema:"only this connection (prv_...), with each source's detail; page does not apply"`
	PageArg
}

// CollectionStatus is every connection's collection state, or one connection's detail.
type CollectionStatus struct {
	Items      []costfluent.CollectionStatus      `json:"items,omitzero"`
	NextPage   int                                `json:"next_page,omitempty"`
	Connection *costfluent.CollectionStatusDetail `json:"connection,omitempty"`
}

func (h *handlers) getCollectionStatus(ctx context.Context, in CollectionStatusInput) (CollectionStatus, error) {
	if in.ConnectionID != "" {
		detail, err := h.client.GetProviderCollectionStatus(ctx, in.ConnectionID)
		if err != nil {
			return CollectionStatus{}, err
		}
		return CollectionStatus{Connection: detail}, nil
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListCollectionStatus(ctx, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return CollectionStatus{}, err
	}
	p := pageOf(resp, page)
	return CollectionStatus{Items: p.Items, NextPage: p.NextPage}, nil
}

func (h *handlers) listBusinessMetrics(ctx context.Context, in WorkspacePageInput) (Page[costfluent.BusinessMetric], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.BusinessMetric]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListBusinessMetrics(ctx, ws, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[costfluent.BusinessMetric]{}, err
	}
	return pageOf(resp, page), nil
}

type BusinessMetricValuesInput struct {
	BusinessMetricID string `json:"business_metric_id" jsonschema:"the business metric's ID, as list_business_metrics names it"`
	Granularity      string `json:"granularity,omitempty" jsonschema:"hour for the UTC hours of a metric by the hour; days when omitted"`
	Dates
	WorkspaceArg
	PageArg
}

func (h *handlers) listBusinessMetricValues(ctx context.Context, in BusinessMetricValuesInput) (Page[costfluent.BusinessMetricValue], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.BusinessMetricValue]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListBusinessMetricValues(ctx, ws, in.BusinessMetricID, &costfluent.BusinessMetricValuesOptions{
		PageOptions: costfluent.PageOptions{Page: page, Limit: pageSize}, StartDate: in.StartDate, EndDate: in.EndDate,
		Granularity: in.Granularity,
	})
	if err != nil {
		return Page[costfluent.BusinessMetricValue]{}, err
	}
	return pageOf(resp, page), nil
}

func (h *handlers) getTagPolicy(ctx context.Context, in WorkspaceArg) (costfluent.TagPolicy, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return costfluent.TagPolicy{}, err
	}
	policy, err := h.client.GetTagPolicy(ctx, ws)
	if err != nil {
		return costfluent.TagPolicy{}, err
	}
	return *policy, nil
}

// PlanUsage is the organization's plan and how much of each of its limits is used.
type PlanUsage struct {
	Entitlement costfluent.Entitlement `json:"entitlement"`
	Usage       costfluent.Usage       `json:"usage"`
}

type PlanUsageInput struct{}

func (h *handlers) getPlanUsage(ctx context.Context, _ PlanUsageInput) (PlanUsage, error) {
	entitlement, err := h.client.GetEntitlement(ctx)
	if err != nil {
		return PlanUsage{}, err
	}
	usage, err := h.client.GetUsage(ctx)
	if err != nil {
		return PlanUsage{}, err
	}
	return PlanUsage{Entitlement: *entitlement, Usage: *usage}, nil
}

type CostForecastInput struct {
	WorkspaceArg
	Months int `json:"months,omitempty" jsonschema:"the months after this one to project, 3 when omitted"`
}

func (h *handlers) getCostForecast(ctx context.Context, in CostForecastInput) (costfluent.CostForecast, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return costfluent.CostForecast{}, err
	}
	forecast, err := h.client.GetCostForecast(ctx, ws, &costfluent.CostForecastOptions{Months: in.Months})
	if err != nil {
		return costfluent.CostForecast{}, err
	}
	return *forecast, nil
}

type CostReportSubscriptionRunsInput struct {
	WorkspaceArg
	SubscriptionID string `json:"subscription_id" jsonschema:"the subscription, as list_cost_report_subscriptions names it"`
	RunID          string `json:"run_id,omitempty" jsonschema:"one run, as this list names it: answers what it sent instead of the list"`
	AppKey         string `json:"app_key,omitempty" jsonschema:"with run_id: the channel kind it is shown as, email, slack or teams; the run's own when omitted"`
	Language       string `json:"language,omitempty" jsonschema:"with run_id: en or de, for an email"`
	PageArg
}

// CostReportSubscriptionRuns is a page of a subscription's runs or, asked for one, what that run sent.
type CostReportSubscriptionRuns struct {
	Items    []costfluent.CostReportSubscriptionRun    `json:"items,omitzero"`
	NextPage int                                       `json:"next_page,omitempty"`
	Run      *costfluent.CostReportSubscriptionPreview `json:"run,omitempty"`
}

var errRunOptions = errors.New("app_key and language choose how one run reads: name its run_id with them")

func (h *handlers) listCostReportSubscriptionRuns(
	ctx context.Context, in CostReportSubscriptionRunsInput,
) (CostReportSubscriptionRuns, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return CostReportSubscriptionRuns{}, err
	}
	if in.RunID != "" {
		run, err := h.client.GetCostReportSubscriptionRun(ctx, ws, in.SubscriptionID, in.RunID, in.AppKey, in.Language)
		if err != nil {
			return CostReportSubscriptionRuns{}, err
		}
		return CostReportSubscriptionRuns{Run: run}, nil
	}
	if in.AppKey != "" || in.Language != "" {
		return CostReportSubscriptionRuns{}, errRunOptions
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListCostReportSubscriptionRuns(ctx, ws, in.SubscriptionID, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return CostReportSubscriptionRuns{}, err
	}
	runs := pageOf(resp, page)
	return CostReportSubscriptionRuns{Items: runs.Items, NextPage: runs.NextPage}, nil
}

type PreviewCostReportSubscriptionInput struct {
	WorkspaceArg
	CostReportID string                 `json:"cost_report_id" jsonschema:"the saved report it would deliver, as list_cost_reports names it"`
	ScheduleType string                 `json:"schedule_type" jsonschema:"daily, weekdays, weekly, monthly or onDemand"`
	AppKey       string                 `json:"app_key,omitempty" jsonschema:"the channel kind it is shown for: email (when omitted), slack or teams"`
	Name         string                 `json:"name,omitempty" jsonschema:"the subscription's name; the report's title when omitted"`
	TimeZone     string                 `json:"time_zone,omitempty" jsonschema:"an IANA time zone; the workspace's when omitted"`
	Language     string                 `json:"language,omitempty" jsonschema:"en or de, for an email; Slack and Teams post in English"`
	Blocks       []SubscriptionBlockArg `json:"blocks,omitempty" jsonschema:"the message's sections in order, as create_cost_report_subscription takes them; the fixed body when omitted"`
}

func (h *handlers) previewCostReportSubscription(
	ctx context.Context, in PreviewCostReportSubscriptionInput,
) (*costfluent.CostReportSubscriptionPreview, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.PreviewCostReportSubscription(ctx, ws, costfluent.PreviewCostReportSubscriptionRequest{
		CostReportID: in.CostReportID, ScheduleType: in.ScheduleType, AppKey: in.AppKey, Name: in.Name,
		TimeZone: in.TimeZone, Language: in.Language, Blocks: subscriptionBlocks(in.Blocks),
	})
}

type CostAlertEventsInput struct {
	WorkspaceArg
	CostAlertID string `json:"cost_alert_id" jsonschema:"the cost alert, as list_cost_alerts names it"`
	PageArg
}

func (h *handlers) listCostAlertEvents(ctx context.Context, in CostAlertEventsInput) (Page[costfluent.CostAlertEvent], error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.CostAlertEvent]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListCostAlertEvents(ctx, ws, in.CostAlertID, &costfluent.PageOptions{Page: page, Limit: pageSize})
	if err != nil {
		return Page[costfluent.CostAlertEvent]{}, err
	}
	return pageOf(resp, page), nil
}

type TagKeysInput struct {
	PageArg
}

func (h *handlers) listTagKeys(ctx context.Context, in TagKeysInput) (Page[costfluent.TagKey], error) {
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListTagKeys(ctx, &costfluent.ListTagKeysOptions{PageOptions: costfluent.PageOptions{Page: page, Limit: pageSize}})
	if err != nil {
		return Page[costfluent.TagKey]{}, err
	}
	return pageOf(resp, page), nil
}

type ListCostEstimatesInput struct {
	WorkspaceArg
	CostEstimateID string `json:"cost_estimate_id,omitempty" jsonschema:"only this estimate, read by its ID with its resources; the other arguments do not apply"`
	State          string `json:"state,omitempty" jsonschema:"only this state: proposed, applied, reconciled, inconclusive or expired"`
	Repository     string `json:"repository,omitempty" jsonschema:"only this repository's"`
	PageArg
}

func (h *handlers) listCostEstimates(ctx context.Context, in ListCostEstimatesInput) (Page[costfluent.CostEstimate], error) {
	if in.CostEstimateID != "" {
		estimate, err := h.client.GetCostEstimate(ctx, in.CostEstimateID)
		if err != nil {
			return Page[costfluent.CostEstimate]{}, err
		}
		return Page[costfluent.CostEstimate]{Items: []costfluent.CostEstimate{*estimate}}, nil
	}
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Page[costfluent.CostEstimate]{}, err
	}
	page := pageOrFirst(in.Page)
	resp, err := h.client.ListCostEstimates(ctx, ws, &costfluent.ListCostEstimatesOptions{
		State: costfluent.CostEstimateState(in.State), Repository: in.Repository,
		PageOptions: costfluent.PageOptions{Page: page, Limit: pageSize},
	})
	if err != nil {
		return Page[costfluent.CostEstimate]{}, err
	}
	return pageOf(resp, page), nil
}

// MonthArg is the calendar month a change read explains.
type MonthArg struct {
	Month string `json:"month" jsonschema:"the calendar month, YYYY-MM"`
}

type CostChangeInput struct {
	WorkspaceArg
	MonthArg
	Dimension string `json:"dimension,omitempty" jsonschema:"what to split the change by: service, resource, account or owner; service when omitted"`
}

func (h *handlers) getCostChange(ctx context.Context, in CostChangeInput) (costfluent.CostChange, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return costfluent.CostChange{}, err
	}
	change, err := h.client.GetCostChange(ctx, ws, in.Month, &costfluent.CostChangeOptions{Dimension: costfluent.CostChangeDimension(in.Dimension)})
	if err != nil {
		return costfluent.CostChange{}, err
	}
	return *change, nil
}

type CostMoversInput struct {
	WorkspaceArg
	Dates
}

// errDatesTogether refuses one end of a window without the other.
var errDatesTogether = errors.New("start_date and end_date go together: send both, or neither for the default window")

func (h *handlers) listCostMovers(ctx context.Context, in CostMoversInput) (costfluent.CostMovers, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return costfluent.CostMovers{}, err
	}
	opts := &costfluent.CostMoversOptions{}
	switch {
	case (in.StartDate == "") != (in.EndDate == ""):
		return costfluent.CostMovers{}, errDatesTogether
	case in.StartDate != "":
		opts.DateInterval, opts.StartDate, opts.EndDate = customInterval, in.StartDate, in.EndDate
	}
	movers, err := h.client.ListCostMovers(ctx, ws, opts)
	if err != nil {
		return costfluent.CostMovers{}, err
	}
	return *movers, nil
}

type DimensionValuesInput struct {
	WorkspaceArg
	Dimension string `json:"dimension" jsonschema:"the slot, such as ServiceName, Region, SubAccount or Tag:<key>"`
	Dates
	FilterArg
	Search string `json:"search,omitempty" jsonschema:"only values containing these words"`
}

func (h *handlers) listDimensionValues(ctx context.Context, in DimensionValuesInput) (costfluent.DimensionValues, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return costfluent.DimensionValues{}, err
	}
	values, err := h.client.ListDimensionValues(ctx, ws, groupings([]string{in.Dimension})[0], &costfluent.DimensionValuesOptions{
		StartDate: in.StartDate, EndDate: in.EndDate, Filter: in.Filter, Search: in.Search,
	})
	if err != nil {
		return costfluent.DimensionValues{}, err
	}
	return *values, nil
}

type PreviewCostReportInput struct {
	WorkspaceArg
	ReportDefinition
}

func (h *handlers) previewCostReport(ctx context.Context, in PreviewCostReportInput) (CostReportResult, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return CostReportResult{}, err
	}
	data, err := h.client.PreviewCostReport(ctx, &costfluent.PreviewCostReportInput{
		WorkspaceID: ws, ChartType: optional(in.ChartType), DateBin: optional(in.DateBin), DateInterval: optional(in.DateInterval),
		StartDate: optional(in.StartDate), EndDate: optional(in.EndDate), Filter: optional(in.Filter), SavedFilterID: optional(in.SavedFilterID), GroupBy: in.groupBy(),
		Settings: in.settings(), IncludeEstimates: in.IncludeEstimates,
	})
	if err != nil {
		return CostReportResult{}, err
	}
	result, err := trimReportSeries(*data)
	if err != nil {
		return CostReportResult{}, err
	}
	result.ConsoleURL, err = h.draftLink(ctx, ws, in.ReportDefinition)
	return result, err
}

// hourBin is the date bin the API previews and the console does not draw.
const hourBin = "hour"

// consoleGrouping is a grouping slot as the console's report address spells it.
type consoleGrouping struct {
	Dimension string  `json:"dimension"`
	Key       *string `json:"key"`
}

// draftLink is the console's new report page holding def as its unsaved draft, or empty when the
// API names no console. The parameters are the console report page's own (its reportSearchSchema,
// beside the console's report draft), whose router reads every value that
// parses as JSON as JSON, so such a string goes quoted, and whose enums start with a capital; a
// filter goes as its JSON document, which the console reads where CQL it does not.
// TestThePreviewLinkIsTheGolden pins the address and the console's report-draft test parses it back.
func (h *handlers) draftLink(ctx context.Context, ws string, def ReportDefinition) (string, error) {
	// The console draws no hourly report, and its report page refuses an address that asks for one.
	if h.me.ConsoleURL == "" || def.DateBin == hourBin {
		return "", nil
	}
	q := url.Values{"ws": {ws}}
	interval := def.DateInterval
	if interval == "" && (def.StartDate != "" || def.EndDate != "") {
		interval = customInterval
	}
	for key, value := range map[string]string{
		"interval": capitalized(interval), "from": def.StartDate, "to": def.EndDate, "granularity": capitalized(def.DateBin),
		"chartType": capitalized(def.ChartType), "measure": def.Measure, "amount": def.Amount,
		"comparisonMode": def.ComparisonMode, "unitCostMetric": def.UnitCostMetricID, "scope": def.SavedFilterID,
	} {
		setSearch(q, key, value)
	}
	for key, flag := range map[string]*bool{
		"amortize": def.Amortize, "includeCredits": def.IncludeCredits, "includeRefunds": def.IncludeRefunds, "includeTax": def.IncludeTax,
		"includeEstimates": def.IncludeEstimates, "forecast": def.ShowForecast, "compare": def.CompareToLastPeriod,
	} {
		if flag != nil {
			q.Set(key, strconv.FormatBool(*flag))
		}
	}
	if def.GroupBy != nil {
		slots := []consoleGrouping{}
		for _, g := range def.groupBy() {
			slots = append(slots, consoleGrouping{Dimension: capitalized(g.Dimension), Key: g.Key})
		}
		b, err := json.Marshal(slots)
		if err != nil {
			return "", err
		}
		q.Set("groupBy", string(b))
	}
	if def.Filter != "" {
		document := def.Filter
		if !json.Valid([]byte(document)) {
			translation, err := h.client.TranslateCostFilter(ctx, def.Filter)
			if err != nil {
				return "", err
			}
			document = translation.Filter
		}
		setSearch(q, "filter", document)
	}
	return h.me.ConsoleURL + "/cost-reports/new?" + q.Encode(), nil
}

// setSearch sets a console address parameter to value, quoted when the console would read it as JSON.
func setSearch(q url.Values, key, value string) {
	if value == "" {
		return
	}
	if json.Valid([]byte(value)) {
		quoted, err := json.Marshal(value)
		if err == nil {
			value = string(quoted)
		}
	}
	q.Set(key, value)
}

// capitalized is an API enum value as the console spells it: lastMonth is LastMonth.
func capitalized(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

type CostChangeTreeInput struct {
	WorkspaceArg
	CostReportID string `json:"cost_report_id,omitempty" jsonschema:"a saved report, read as saved; the dates and filter do not apply"`
	Dates
	FilterArg
	GroupingArgs
	Compare string `json:"compare,omitempty" jsonschema:"previousPeriod or samePeriodLastYear; previousPeriod when omitted"`
}

func (h *handlers) getCostChangeTree(ctx context.Context, in CostChangeTreeInput) (costfluent.CostChangeTree, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return costfluent.CostChangeTree{}, err
	}
	tree, err := h.client.GetCostChangeTree(ctx, costfluent.CostChangeTreeParams{
		WorkspaceID: ws, CostReportID: in.CostReportID, StartDate: in.StartDate, EndDate: in.EndDate, Filter: in.Filter,
		GroupBy: in.GroupBy, Compare: in.Compare,
	})
	if err != nil {
		return costfluent.CostChangeTree{}, err
	}
	return *tree, nil
}

type DashboardWidgetDataInput struct {
	WorkspaceArg
	DashboardID string `json:"dashboard_id" jsonschema:"the dashboard, as list_dashboards names it"`
	WidgetID    string `json:"widget_id" jsonschema:"the report widget, as the dashboard lists its widgets"`
}

func (h *handlers) getDashboardWidgetData(ctx context.Context, in DashboardWidgetDataInput) (CostReportResult, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return CostReportResult{}, err
	}
	data, err := h.client.GetDashboardWidgetData(ctx, ws, in.DashboardID, in.WidgetID)
	if err != nil {
		return CostReportResult{}, err
	}
	result, err := trimReportSeries(*data)
	result.ConsoleURL = h.consoleLink("/dashboards/", in.DashboardID, ws)
	return result, err
}

// suggestedTop is how many of a dimension's components suggest_group_by weighs: a grouping whose
// three largest components hold most of the change is one a reader can act on.
const suggestedTop = 3

// changeSlots are the group_by slot each change dimension is read by in query_costs and the
// report tools.
var changeSlots = map[costfluent.CostChangeDimension]string{
	costfluent.CostChangeDimensionService:  "ServiceName",
	costfluent.CostChangeDimensionResource: "ResourceName",
	costfluent.CostChangeDimensionAccount:  "SubAccount",
	costfluent.CostChangeDimensionOwner:    "Segment",
}

// GroupingSuggestion is one dimension a month's change splits by: the share of the change its three
// largest components hold, from 0 to 1, those components, and the group_by slot that reads it.
type GroupingSuggestion struct {
	Dimension costfluent.CostChangeDimension `json:"dimension"`
	GroupBy   string                         `json:"group_by"`
	Share     float64                        `json:"share"`
	Top       []string                       `json:"top"`
}

// GroupBySuggestions are the dimensions of a month's change, the one whose top components hold the
// most of it first.
type GroupBySuggestions struct {
	Month       string               `json:"month"`
	Suggestions []GroupingSuggestion `json:"suggestions"`
}

type SuggestGroupByInput struct {
	WorkspaceArg
	MonthArg
}

// suggestGroupBy reads the month's change once per dimension and ranks the dimensions by the share
// of the change their three largest components hold. A currency's share is the absolute change of
// those components over it plus the absolute residual, so components that offset each other count
// as the change they make; a dimension's share is the mean over the currencies that changed, since
// amounts in different currencies are never added. Shares compare exactly, as rationals.
func (h *handlers) suggestGroupBy(ctx context.Context, in SuggestGroupByInput) (GroupBySuggestions, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return GroupBySuggestions{}, err
	}
	type ranked struct {
		GroupingSuggestion
		share *big.Rat
	}
	var all []ranked
	top := suggestedTop
	for _, dimension := range costfluent.CostChangeDimensions() {
		change, err := h.client.GetCostChange(ctx, ws, in.Month, &costfluent.CostChangeOptions{Dimension: dimension, TopN: &top})
		if err != nil {
			return GroupBySuggestions{}, err
		}
		share, names, err := topShare(change.Currencies)
		if err != nil {
			return GroupBySuggestions{}, err
		}
		f, _ := share.Float64()
		all = append(all, ranked{GroupingSuggestion{Dimension: dimension, GroupBy: changeSlots[dimension], Share: f, Top: names}, share})
	}
	slices.SortStableFunc(all, func(a, b ranked) int { return b.share.Cmp(a.share) })
	out := GroupBySuggestions{Month: in.Month, Suggestions: make([]GroupingSuggestion, 0, len(all))}
	for _, r := range all {
		out.Suggestions = append(out.Suggestions, r.GroupingSuggestion)
	}
	return out, nil
}

// topShare is the mean share of the change the ranked components hold over the currencies that
// changed, and at most suggestedTop distinct component values of those currencies, the first one's largest first
// as the API ranks them, a value ranked in two currencies named once.
func topShare(currencies []costfluent.CostChangeCurrency) (*big.Rat, []string, error) {
	sum, counted := new(big.Rat), 0
	names := []string{}
	for _, c := range currencies {
		held := new(big.Rat)
		for _, component := range c.Components {
			r, err := component.Change.Rat()
			if err != nil {
				return nil, nil, err
			}
			held.Add(held, r.Abs(r))
		}
		residual, err := c.Residual.Rat()
		if err != nil {
			return nil, nil, err
		}
		whole := new(big.Rat).Add(held, residual.Abs(residual))
		if whole.Sign() == 0 {
			continue
		}
		for _, component := range c.Components {
			if len(names) < suggestedTop && !slices.Contains(names, component.Value) {
				names = append(names, component.Value)
			}
		}
		sum.Add(sum, held.Quo(held, whole))
		counted++
	}
	if counted == 0 {
		return sum, names, nil
	}
	return sum.Quo(sum, big.NewRat(int64(counted), 1)), names, nil
}
