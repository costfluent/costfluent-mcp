package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
)

// The write tools create and change Costfluent objects. None deletes one, and none takes an input
// whose omission removes something: an update sends only the fields the call names, and where the
// API replaces a whole list (a budget's thresholds, a cost alert's channels) the tool reads the
// object first and sends back what it holds with what the call adds, under If-Match, so a change
// made in between fails the call rather than being overwritten.

// optional is s as an optional field: nil when the call left it out.
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// optionalDecimal is s as an optional amount: nil when the call left it out.
func optionalDecimal(s string) *costfluent.Decimal {
	if s == "" {
		return nil
	}
	d := costfluent.Decimal(s)
	return &d
}

var errNothingToChange = errors.New("name at least one field to change; every field left out keeps its value")

type CreateAnnotationInput struct {
	WorkspaceArg
	Date           string   `json:"date,omitempty" jsonschema:"the day the note stands on, YYYY-MM-DD"`
	Text           string   `json:"text" jsonschema:"the note, at most 1,000 characters"`
	CostReportIDs  []string `json:"cost_report_ids,omitempty" jsonschema:"the saved reports the note stands on, one to ten, as list_cost_reports names them"`
	WholeWorkspace bool     `json:"whole_workspace,omitempty" jsonschema:"true to pin the note to every report, naming none"`
	Tags           []string `json:"tags,omitempty" jsonschema:"up to ten tags"`
	URL            string   `json:"url,omitempty" jsonschema:"an https link, such as the pipeline run"`
	Context        []string `json:"context,omitempty" jsonschema:"up to ten key=value pairs, such as commit=3f2a9c1"`
	OccurredAt     string   `json:"occurred_at,omitempty" jsonschema:"when it happened, RFC 3339, such as 2026-11-20T14:30:00Z"`
	AppliesTo      string   `json:"applies_to,omitempty" jsonschema:"a whole-workspace note's scope, as a filter of in clauses on provider, service, account, tag or virtual tag"`
	Category       string   `json:"category,omitempty" jsonschema:"what it is about: business, technical or provider"`
}

func (h *handlers) createAnnotation(ctx context.Context, in CreateAnnotationInput) (*costfluent.Annotation, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	pairs, err := annotationContext(in.Context)
	if err != nil {
		return nil, err
	}
	var occurredAt *time.Time
	if in.OccurredAt != "" {
		at, err := time.Parse(time.RFC3339, in.OccurredAt)
		if err != nil {
			return nil, fmt.Errorf("occurred_at %q is not an RFC 3339 instant such as 2026-11-20T14:30:00Z", in.OccurredAt)
		}
		utc := at.UTC()
		occurredAt = &utc
	}
	reports := in.CostReportIDs
	if reports == nil {
		reports = []string{}
	}
	return h.client.CreateAnnotation(ctx, &costfluent.CreateAnnotationInput{
		WorkspaceID: ws, Date: in.Date, Text: in.Text, CostReportIDs: reports,
		WholeWorkspace: in.WholeWorkspace, Tags: in.Tags, URL: in.URL, Context: pairs,
		OccurredAt: occurredAt, AppliesTo: in.AppliesTo, Category: in.Category,
	})
}

// annotationContext reads key=value pairs, the one form a command line can repeat, into the
// note's keys and values; the API holds each key and value to its own rules.
func annotationContext(pairs []string) ([]costfluent.AnnotationContextEntry, error) {
	entries := make([]costfluent.AnnotationContextEntry, 0, len(pairs))
	for _, pair := range pairs {
		key, value, found := strings.Cut(pair, "=")
		if !found || strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("context %q is not key=value", pair)
		}
		entries = append(entries, costfluent.AnnotationContextEntry{Key: strings.TrimSpace(key), Value: strings.TrimSpace(value)})
	}
	return entries, nil
}

// ReportDefinition is a cost report's definition as a create, an update or a preview takes it. A
// field left out is the API's default on a create or a preview and the report's own on an update.
type ReportDefinition struct {
	ChartType string `json:"chart_type,omitempty" jsonschema:"line, bar, stackedBar, area, pie, table or waterfall, which needs a comparison; stackedBar when new"`
	DateBin   string `json:"date_bin,omitempty" jsonschema:"hour (UTC), day, week, month, quarter, or cumulative for a daily running total"`
	DateRange
	FilterArg
	SavedFilterArg
	GroupingArgs
	Measure             string `json:"measure,omitempty" jsonschema:"cost, usage (consumed quantity), normalizedUsage (EC2 and RDS hours by size) or count (resources, or count_of)"`
	CountOf             string `json:"count_of,omitempty" jsonschema:"for measure count, what to count instead of resources, written as group_by: SubAccount, Tag:<key>"`
	Amortize            *bool  `json:"amortize,omitempty" jsonschema:"true for effective cost, false for billed"`
	Amount              string `json:"amount,omitempty" jsonschema:"billed, effective, list or contracted cost, over amortize"`
	IncludeCredits      *bool  `json:"include_credits,omitempty" jsonschema:"whether credits count"`
	IncludeRefunds      *bool  `json:"include_refunds,omitempty" jsonschema:"whether refunds count"`
	IncludeTax          *bool  `json:"include_tax,omitempty" jsonschema:"whether tax counts"`
	IncludeEstimates    *bool  `json:"include_estimates,omitempty" jsonschema:"show monthly-billed sources' unbilled days as an estimate"`
	ShowForecast        *bool  `json:"show_forecast,omitempty" jsonschema:"show a forecast"`
	CompareToLastPeriod *bool  `json:"compare_to_last_period,omitempty" jsonschema:"show a comparison"`
	ComparisonMode      string `json:"comparison_mode,omitempty" jsonschema:"turns the comparison on with previousPeriod or samePeriodLastYear"`
	UnitCostMetricID    string `json:"unit_cost_metric_id,omitempty" jsonschema:"a business metric to divide by, from list_business_metrics"`
}

// ReportFields are a saved report's definition and the folder it is filed in.
type ReportFields struct {
	ReportDefinition
	FolderID string `json:"folder_id,omitempty" jsonschema:"the folder to file the report in"`
}

// settingsGiven reports whether the call names any of the report's settings.
func (f ReportDefinition) settingsGiven() bool {
	return f.Measure != "" || f.CountOf != "" || f.Amount != "" || f.Amortize != nil || f.IncludeCredits != nil || f.IncludeRefunds != nil ||
		f.IncludeTax != nil || f.IncludeEstimates != nil || f.ShowForecast != nil || f.CompareToLastPeriod != nil ||
		f.ComparisonMode != "" || f.UnitCostMetricID != ""
}

func (f ReportDefinition) settings() *costfluent.CostReportSettingsInput {
	if !f.settingsGiven() {
		return nil
	}
	compare := f.CompareToLastPeriod
	if compare == nil && f.ComparisonMode != "" {
		// Choosing what to compare with turns the comparison on, as the console's picker does.
		on := true
		compare = &on
	}
	return &costfluent.CostReportSettingsInput{
		Measure: f.Measure, CountOf: countOf(f.CountOf), Amount: f.Amount, Amortize: f.Amortize, IncludeCredits: f.IncludeCredits, IncludeRefunds: f.IncludeRefunds,
		IncludeTax: f.IncludeTax, IncludeEstimates: f.IncludeEstimates, ShowForecast: f.ShowForecast, CompareToLastPeriod: compare,
		ComparisonMode: f.ComparisonMode, UnitCostMetricID: optional(f.UnitCostMetricID),
	}
}

// groupBy is the grouping the call names, or nil when it names none: an empty grouping asks the API
// for one total, which only a call that says so should get.
func (f ReportDefinition) groupBy() []costfluent.Grouping {
	if f.GroupBy == nil {
		return nil
	}
	return groupings(f.GroupBy)
}

type CreateCostReportInput struct {
	WorkspaceArg
	Title string `json:"title" jsonschema:"the report's title"`
	ReportFields
}

func (h *handlers) createCostReport(ctx context.Context, in CreateCostReportInput) (*costfluent.CostReport, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.CreateCostReport(ctx, &costfluent.CreateCostReportInput{
		WorkspaceID: ws, Title: in.Title, FolderID: optional(in.FolderID), ChartType: optional(in.ChartType),
		DateBin: optional(in.DateBin), DateInterval: optional(in.DateInterval), StartDate: optional(in.StartDate),
		EndDate: optional(in.EndDate), Filter: optional(in.Filter), SavedFilterID: optional(in.SavedFilterID), GroupBy: in.groupBy(), Settings: in.settings(),
	})
}

type UpdateCostReportInput struct {
	CostReportID string `json:"cost_report_id" jsonschema:"the report to change, from list_cost_reports"`
	WorkspaceArg
	Title string `json:"title,omitempty" jsonschema:"the report's new title"`
	ReportFields
}

func (h *handlers) updateCostReport(ctx context.Context, in UpdateCostReportInput) (*costfluent.CostReport, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	input := &costfluent.UpdateCostReportInput{
		Title: optional(in.Title), FolderID: optional(in.FolderID), ChartType: optional(in.ChartType),
		DateBin: optional(in.DateBin), DateInterval: optional(in.DateInterval), StartDate: optional(in.StartDate),
		EndDate: optional(in.EndDate), Filter: optional(in.Filter), SavedFilterID: optional(in.SavedFilterID), GroupBy: in.groupBy(), Settings: in.settings(),
	}
	if reflect.ValueOf(*input).IsZero() {
		return nil, errNothingToChange
	}
	var opts []costfluent.RequestOption
	if input.Settings != nil {
		// The API takes a report's unit cost metric and comparison window as the settings send them,
		// so settings that leave them out would remove them: they go back as the report holds them.
		current, err := h.client.GetCostReport(ctx, ws, in.CostReportID)
		if err != nil {
			return nil, err
		}
		held := current.Settings
		if in.UnitCostMetricID == "" {
			input.Settings.UnitCostMetricID = held.UnitCostMetricID
			input.Settings.UnitCostLabelFilter = held.UnitCostLabelFilter
		}
		// What a count counts is taken as sent too, and refused beside any other measure, so it goes
		// back only while the report still counts.
		if in.CountOf == "" && (in.Measure == costfluent.MeasureCount || in.Measure == "" && held.Measure == costfluent.MeasureCount) {
			input.Settings.CountOf = held.CountOf
		}
		// A report compares with a fixed window before its mode, so a mode the call names drops it.
		if in.ComparisonMode == "" {
			input.Settings.ComparisonStartDate = held.ComparisonStartDate
			input.Settings.ComparisonEndDate = held.ComparisonEndDate
		}
		opts = append(opts, costfluent.IfMatch(current.ETag))
	}
	return h.client.UpdateCostReport(ctx, ws, in.CostReportID, input, opts...)
}

// thresholds reads budget alert thresholds written as a percent, or percent:basis.
func thresholds(raw []string) ([]costfluent.BudgetAlertInput, error) {
	out := make([]costfluent.BudgetAlertInput, 0, len(raw))
	for _, r := range raw {
		percent, basis, _ := strings.Cut(strings.TrimSpace(r), ":")
		n, err := strconv.Atoi(percent)
		if err != nil {
			return nil, fmt.Errorf("alert threshold %q is not a whole percent, optionally followed by :actual or :forecast", r)
		}
		out = append(out, costfluent.BudgetAlertInput{ThresholdPercent: n, Basis: cmp.Or(basis, costfluent.BudgetAlertBasisActual)})
	}
	return out, nil
}

type CreateBudgetInput struct {
	WorkspaceArg
	Name     string `json:"name" jsonschema:"the budget's name"`
	Currency string `json:"currency" jsonschema:"the budget's ISO 4217 currency, such as USD"`
	Amount   string `json:"amount" jsonschema:"every period's amount, a decimal, such as 5000 or 1250.50"`
	// The first period's first day, worded as Dates words every start_date; the tool's description
	// says what it is here.
	StartDate       string   `json:"start_date,omitempty" jsonschema:"first day, YYYY-MM-DD"`
	IntervalCount   int      `json:"interval_count,omitempty" jsonschema:"how many interval units a period lasts; 1 when omitted"`
	IntervalUnit    string   `json:"interval_unit,omitempty" jsonschema:"day, week, month or year; month when omitted, so a quarter is 3 months"`
	Measure         string   `json:"measure,omitempty" jsonschema:"cost (the default) or usage, which counts usage_unit on cost_report_id's rows"`
	UsageUnit       string   `json:"usage_unit,omitempty" jsonschema:"the one usage unit a usage budget counts, such as Tokens"`
	CostReportID    string   `json:"cost_report_id,omitempty" jsonschema:"the saved report whose costs the budget measures, as list_cost_reports names it; the whole workspace when neither it nor segment_id is given"`
	SegmentID       string   `json:"segment_id,omitempty" jsonschema:"the allocation segment whose costs the budget measures"`
	CostAmount      string   `json:"cost_amount,omitempty" jsonschema:"the cost a workspace or segment budget counts: billed, effective (default), list or contracted"`
	AlertThresholds []string `json:"alert_thresholds,omitempty" jsonschema:"the thresholds that notify, each a whole percent of the period's amount from 1 to 200, held against the spend so far, or followed by :forecast to be held against the forecast for the period's end, which a usage budget refuses, such as 80 or 100:forecast"`
	AppIDs          []string `json:"app_ids,omitempty" jsonschema:"the notification channels every threshold notifies"`
}

func (h *handlers) createBudget(ctx context.Context, in CreateBudgetInput) (*costfluent.Budget, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	alerts, err := thresholds(in.AlertThresholds)
	if err != nil {
		return nil, err
	}
	return h.client.CreateBudget(ctx, &costfluent.CreateBudgetInput{
		WorkspaceID: ws, Name: in.Name, Currency: in.Currency, Amount: optionalDecimal(in.Amount),
		StartDate: optional(in.StartDate), IntervalCount: in.IntervalCount, IntervalUnit: in.IntervalUnit,
		Measure: in.Measure, UsageUnit: optional(in.UsageUnit), CostReportID: optional(in.CostReportID),
		SegmentID: optional(in.SegmentID), CostAmount: optional(in.CostAmount), Alerts: alerts, AppIDs: in.AppIDs,
	})
}

// maxBudgetAlerts is the most alerts the Public API lets a budget hold: each whole percent from 1 to
// 200, against the spend and against the forecast.
const maxBudgetAlerts = 400

// withoutRepeats appends to held each item of add it does not yet hold, in add's order, and returns
// it. It tracks what is held in a set, so its cost is linear in both lists: the hosted server merges
// whatever a 1 MiB body names, and scanning held for each item is quadratic, which holds a core the
// container shares with every organization for seconds on such a list.
func withoutRepeats[T comparable](held, add []T) []T {
	seen := make(map[T]struct{}, len(held)+len(add))
	for _, v := range held {
		seen[v] = struct{}{}
	}
	for _, v := range add {
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			held = append(held, v)
		}
	}
	return held
}

type UpdateBudgetInput struct {
	BudgetID           string   `json:"budget_id" jsonschema:"the budget to change, as list_budgets names it"`
	Name               string   `json:"name,omitempty" jsonschema:"the budget's new name"`
	Amount             string   `json:"amount,omitempty" jsonschema:"every period's new amount, a decimal"`
	CostReportID       string   `json:"cost_report_id,omitempty" jsonschema:"move the budget onto this saved report's costs"`
	SegmentID          string   `json:"segment_id,omitempty" jsonschema:"move the budget onto this allocation segment's costs"`
	CostAmount         string   `json:"cost_amount,omitempty" jsonschema:"count billed, effective (default), list or contracted cost; a report or usage budget refuses it"`
	AddAlertThresholds []string `json:"add_alert_thresholds,omitempty" jsonschema:"thresholds to add beside the budget's own, which all stay, each a whole percent of the period's amount from 1 to 200, held against the spend so far, or followed by :forecast to be held against the forecast for the period's end, which a usage budget refuses, such as 80 or 100:forecast"`
}

func (h *handlers) updateBudget(ctx context.Context, in UpdateBudgetInput) (*costfluent.Budget, error) {
	add, err := thresholds(in.AddAlertThresholds)
	if err != nil {
		return nil, err
	}
	input := &costfluent.UpdateBudgetInput{
		Name: optional(in.Name), Amount: optionalDecimal(in.Amount),
		CostReportID: optional(in.CostReportID), SegmentID: optional(in.SegmentID), CostAmount: optional(in.CostAmount),
	}
	if reflect.ValueOf(*input).IsZero() && len(add) == 0 {
		return nil, errNothingToChange
	}
	var opts []costfluent.RequestOption
	if len(add) > 0 {
		// The API replaces a budget's thresholds with the list an update sends, so the list goes
		// with every threshold the budget holds: one the call does not name is never removed.
		// The hosted server takes any list its 1 MiB body holds, so a list naming more distinct
		// thresholds than the API's bound, which the merged list could then only exceed, is refused
		// here, before it costs the read. Repeats do not count: the merge sends each threshold once.
		if n := len(withoutRepeats(nil, add)); n > maxBudgetAlerts {
			return nil, fmt.Errorf("add_alert_thresholds names %d distinct thresholds; a budget holds at most %d", n, maxBudgetAlerts)
		}
		current, err := h.client.GetBudget(ctx, in.BudgetID)
		if err != nil {
			return nil, err
		}
		alerts := make([]costfluent.BudgetAlertInput, 0, len(current.Alerts)+len(add))
		for _, a := range current.Alerts {
			alerts = append(alerts, costfluent.BudgetAlertInput{ThresholdPercent: a.ThresholdPercent, Basis: a.Basis})
		}
		alerts = withoutRepeats(alerts, add)
		input.Alerts = &alerts
		opts = append(opts, costfluent.IfMatch(current.ETag))
	}
	return h.client.UpdateBudget(ctx, in.BudgetID, input, opts...)
}

// CostAlertConditionArgs are a condition alert's condition, flat, because the CLI gives each tool
// argument a flag and an object argument has no flag form. Any of them given sends the condition.
type CostAlertConditionArgs struct {
	RollingDays   *int     `json:"rolling_days,omitempty" jsonschema:"condition: settled days, 1 to 90; or to_date"`
	ToDate        string   `json:"to_date,omitempty" jsonschema:"condition: week, month or quarter; or rolling_days"`
	Weekdays      []string `json:"weekdays,omitempty" jsonschema:"condition: days summed, such as saturday"`
	Compare       string   `json:"compare,omitempty" jsonschema:"condition: none, shiftDays, previousPeriod or filter"`
	ShiftDays     *int     `json:"shift_days,omitempty" jsonschema:"condition: 1 to 365, with shiftDays"`
	CompareFilter string   `json:"compare_filter,omitempty" jsonschema:"condition: CQL, with filter"`
	Direction     string   `json:"direction,omitempty" jsonschema:"condition: rise, drop or either"`
	By            string   `json:"by,omitempty" jsonschema:"condition: amount or percent"`
	Measure       string   `json:"measure,omitempty" jsonschema:"condition: cost, unitCost, grossMargin or commitmentCoverage"`
}

// condition is the condition the arguments name, nil when they name none.
func (c CostAlertConditionArgs) condition() *costfluent.CostAlertCondition {
	if reflect.ValueOf(c).IsZero() {
		return nil
	}
	return &costfluent.CostAlertCondition{
		RollingDays: c.RollingDays, ToDate: optional(c.ToDate), Weekdays: c.Weekdays, Compare: c.Compare,
		ShiftDays: c.ShiftDays, CompareFilter: optional(c.CompareFilter), Direction: c.Direction, By: c.By, Measure: c.Measure,
	}
}

var errOneAlertGrouping = errors.New("a cost alert is evaluated per group of one grouping: group_by names one")

// alertGrouping is the one grouping a condition or anomaly alert's group_by names, parsed as a report's.
func alertGrouping(groupBy []string) (*costfluent.Grouping, error) {
	switch len(groupBy) {
	case 0:
		return nil, nil
	case 1:
		parsed := groupings(groupBy)
		return &parsed[0], nil
	default:
		return nil, errOneAlertGrouping
	}
}

// UnitCostArgs are what a unitCostAbove alert, or a condition on unitCost or grossMargin, divides
// by, as a report's unit cost takes them.
type UnitCostArgs struct {
	UnitCostMetricID string   `json:"unit_cost_metric_id,omitempty" jsonschema:"for unitCostAbove, unitCost and grossMargin, bmt_..."`
	UnitCostLabels   []string `json:"unit_cost_labels,omitempty" jsonschema:"label pairs, such as region=eu"`
	UnitCostScale    *int     `json:"unit_cost_scale,omitempty" jsonschema:"units per figure: 1, 100, 1000, 1000000 or 1000000000"`
}

var errUnitCostLabel = errors.New("unit_cost_labels holds label=value pairs, such as region=eu")

// labelFilter is the label filter unit_cost_labels names: one condition per label column, in the
// order first named, its values each once.
func (u UnitCostArgs) labelFilter() ([]costfluent.UnitCostLabelCondition, error) {
	var filter []costfluent.UnitCostLabelCondition
	at := map[string]int{}
	for _, pair := range u.UnitCostLabels {
		key, value, ok := strings.Cut(pair, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || key == "" || value == "" {
			return nil, errUnitCostLabel
		}
		i, seen := at[key]
		if !seen {
			i = len(filter)
			at[key] = i
			filter = append(filter, costfluent.UnitCostLabelCondition{Key: key})
		}
		if !slices.Contains(filter[i].Values, value) {
			filter[i].Values = append(filter[i].Values, value)
		}
	}
	return filter, nil
}

type CreateCostAlertInput struct {
	WorkspaceArg
	Name             string   `json:"name" jsonschema:"the alert's name"`
	ThresholdType    string   `json:"threshold_type" jsonschema:"absolute, percentageIncrease (over comparison_period), budgetPercentage (month to date), tagCoverageBelow, unitCostAbove (7-day cost per unit), condition or anomaly"`
	ThresholdValue   string   `json:"threshold_value" jsonschema:"a decimal amount or percent; 0 or more for anomaly"`
	ComparisonPeriod string   `json:"comparison_period,omitempty" jsonschema:"previousDay, previousWeek, previousMonth, sameDayLastMonth or previousQuarter"`
	MinimumAmount    string   `json:"minimum_amount,omitempty" jsonschema:"percentageIncrease: smallest increase, a decimal"`
	ProviderIDs      []string `json:"provider_ids,omitempty" jsonschema:"connections (prv_...) watched; all when omitted"`
	FilterArg
	SavedFilterArg
	AppIDs                     []string `json:"app_ids,omitempty" jsonschema:"the channels it notifies"`
	EvaluationFrequencyMinutes *int     `json:"evaluation_frequency_minutes,omitempty" jsonschema:"minutes between evaluations; 60 when omitted"`
	CostAlertConditionArgs
	GroupingArgs
	Severity string `json:"severity,omitempty" jsonschema:"info, warning or critical"`
	Amount   string `json:"amount,omitempty" jsonschema:"billed, effective, list or contracted"`
	UnitCostArgs
	Blocks []AlertBlockArg `json:"blocks,omitempty" jsonschema:"up to 3 message breakdowns"`
}

// AlertBlockArg is one breakdown of an alert's message. A changes block's direction, layout and
// thresholds take the API's defaults, which keeps the two alert tools within their size budget.
type AlertBlockArg struct {
	Kind    string   `json:"kind" jsonschema:"topGroups or changes"`
	GroupBy []string `json:"group_by" jsonschema:"1 to 3 groupings"`
	Limit   *int     `json:"limit,omitempty" jsonschema:"5 to 20 rows"`
}

func alertBlocks(args []AlertBlockArg) []costfluent.CostReportSubscriptionBlock {
	blocks := make([]SubscriptionBlockArg, 0, len(args))
	for _, b := range args {
		blocks = append(blocks, SubscriptionBlockArg{Kind: b.Kind, GroupBy: b.GroupBy, Limit: b.Limit})
	}
	return subscriptionBlocks(blocks)
}

func (h *handlers) createCostAlert(ctx context.Context, in CreateCostAlertInput) (*costfluent.CostAlert, error) {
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
	return h.client.CreateCostAlert(ctx, &costfluent.CreateCostAlertInput{
		WorkspaceID: ws, Name: in.Name, ThresholdType: in.ThresholdType, ThresholdValue: costfluent.Decimal(in.ThresholdValue),
		ComparisonPeriod: optional(in.ComparisonPeriod), MinimumAmount: optionalDecimal(in.MinimumAmount),
		ProviderIDs: in.ProviderIDs, Filter: optional(in.Filter), SavedFilterID: optional(in.SavedFilterID), AppIDs: in.AppIDs,
		EvaluationFrequencyMinutes: in.EvaluationFrequencyMinutes,
		Condition:                  in.condition(), GroupBy: grouping, Severity: optional(in.Severity), Amount: optional(in.Amount),
		UnitCostMetricID: optional(in.UnitCostMetricID), UnitCostLabelFilter: labels, UnitCostScale: in.UnitCostScale,
		Blocks: alertBlocks(in.Blocks),
	})
}

var errEmptyProviders = errors.New("provider_ids names at least one connection; omit it to keep the ones the alert watches")

type UpdateCostAlertInput struct {
	CostAlertID string `json:"cost_alert_id" jsonschema:"the cost alert"`
	WorkspaceArg
	Name             string   `json:"name,omitempty" jsonschema:"new name"`
	ThresholdType    string   `json:"threshold_type,omitempty" jsonschema:"absolute, percentageIncrease (over comparison_period), budgetPercentage (month to date), tagCoverageBelow, unitCostAbove (7-day cost per unit), condition or anomaly"`
	ThresholdValue   string   `json:"threshold_value,omitempty" jsonschema:"a decimal amount or percent; 0 or more for anomaly"`
	ComparisonPeriod string   `json:"comparison_period,omitempty" jsonschema:"previousDay, previousWeek, previousMonth, sameDayLastMonth or previousQuarter"`
	MinimumAmount    string   `json:"minimum_amount,omitempty" jsonschema:"percentageIncrease: smallest increase, a decimal; 0 removes it"`
	ProviderIDs      []string `json:"provider_ids,omitempty" jsonschema:"connections (prv_...) to watch instead, at least one"`
	FilterArg
	SavedFilterArg
	AddAppIDs                  []string `json:"add_app_ids,omitempty" jsonschema:"channels added beside its own"`
	EvaluationFrequencyMinutes *int     `json:"evaluation_frequency_minutes,omitempty" jsonschema:"minutes between evaluations"`
	CostAlertConditionArgs
	GroupingArgs
	ClearGroupBy bool   `json:"clear_group_by,omitempty" jsonschema:"removes the grouping"`
	Severity     string `json:"severity,omitempty" jsonschema:"info, warning or critical"`
	Amount       string `json:"amount,omitempty" jsonschema:"billed, effective, list or contracted"`
	UnitCostArgs
	Blocks      []AlertBlockArg `json:"blocks,omitempty" jsonschema:"message breakdowns replacing its own"`
	ClearBlocks bool            `json:"clear_blocks,omitempty" jsonschema:"removes them"`
}

func (h *handlers) updateCostAlert(ctx context.Context, in UpdateCostAlertInput) (*costfluent.CostAlert, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if in.ProviderIDs != nil && len(in.ProviderIDs) == 0 {
		return nil, errEmptyProviders
	}
	if in.ClearBlocks && len(in.Blocks) > 0 {
		return nil, errBlocksAndClear
	}
	grouping, err := alertGrouping(in.GroupBy)
	if err != nil {
		return nil, err
	}
	labels, err := in.labelFilter()
	if err != nil {
		return nil, err
	}
	input := &costfluent.UpdateCostAlertInput{
		Name: optional(in.Name), ThresholdType: optional(in.ThresholdType), ThresholdValue: optionalDecimal(in.ThresholdValue),
		ComparisonPeriod: optional(in.ComparisonPeriod), MinimumAmount: optionalDecimal(in.MinimumAmount),
		Filter: optional(in.Filter), SavedFilterID: optional(in.SavedFilterID), EvaluationFrequencyMinutes: in.EvaluationFrequencyMinutes,
		Condition: in.condition(), GroupBy: grouping, ClearGroupBy: in.ClearGroupBy,
		Severity: optional(in.Severity), Amount: optional(in.Amount),
		UnitCostMetricID: optional(in.UnitCostMetricID), UnitCostLabelFilter: labels, UnitCostScale: in.UnitCostScale,
	}
	if in.ProviderIDs != nil {
		input.ProviderIDs = &in.ProviderIDs
	}
	// Blocks left out stay as stored; an empty list, which clear_blocks sends, removes them.
	if len(in.Blocks) > 0 || in.ClearBlocks {
		blocks := alertBlocks(in.Blocks)
		input.Blocks = &blocks
	}
	if reflect.ValueOf(*input).IsZero() && len(in.AddAppIDs) == 0 {
		return nil, errNothingToChange
	}
	var opts []costfluent.RequestOption
	if len(in.AddAppIDs) > 0 {
		// The API replaces an alert's channels with the list an update sends, so the list goes with
		// every channel the alert holds: one the call does not name is never removed.
		current, err := h.client.GetCostAlert(ctx, ws, in.CostAlertID)
		if err != nil {
			return nil, err
		}
		apps := withoutRepeats(slices.Clone(current.AppIDs), in.AddAppIDs)
		input.AppIDs = &apps
		opts = append(opts, costfluent.IfMatch(current.ETag))
	}
	return h.client.UpdateCostAlert(ctx, ws, in.CostAlertID, input, opts...)
}

type CostAlertInput struct {
	CostAlertID string `json:"cost_alert_id" jsonschema:"the cost alert"`
	WorkspaceArg
}

// Changed is what a write that answers with no object did.
type Changed struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func (h *handlers) pauseCostAlert(ctx context.Context, in CostAlertInput) (Changed, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Changed{}, err
	}
	if err := h.client.PauseCostAlert(ctx, ws, in.CostAlertID); err != nil {
		return Changed{}, err
	}
	return Changed{ID: in.CostAlertID, Status: "paused"}, nil
}

func (h *handlers) resumeCostAlert(ctx context.Context, in CostAlertInput) (Changed, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Changed{}, err
	}
	if err := h.client.ResumeCostAlert(ctx, ws, in.CostAlertID); err != nil {
		return Changed{}, err
	}
	return Changed{ID: in.CostAlertID, Status: "active"}, nil
}

func (h *handlers) archiveCostAlert(ctx context.Context, in CostAlertInput) (*costfluent.CostAlert, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.ArchiveCostAlert(ctx, ws, in.CostAlertID)
}

func (h *handlers) restoreCostAlert(ctx context.Context, in CostAlertInput) (*costfluent.CostAlert, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.RestoreCostAlert(ctx, ws, in.CostAlertID)
}

func (h *handlers) duplicateCostAlert(ctx context.Context, in CostAlertInput) (*costfluent.CostAlert, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.DuplicateCostAlert(ctx, ws, in.CostAlertID)
}

func (h *handlers) sendCostAlertTest(ctx context.Context, in CostAlertInput) (Changed, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Changed{}, err
	}
	if err := h.client.SendCostAlertTest(ctx, ws, in.CostAlertID); err != nil {
		return Changed{}, err
	}
	return Changed{ID: in.CostAlertID, Status: "testSent"}, nil
}

type MarkCostAlertEventExpectedInput struct {
	CostAlertID string `json:"cost_alert_id" jsonschema:"the cost alert that fired"`
	EventID     string `json:"event_id" jsonschema:"the firing, an alrt_evt_ id"`
	Note        string `json:"note,omitempty" jsonschema:"why it was expected, up to 1000 characters"`
	WorkspaceArg
}

func (h *handlers) markCostAlertEventExpected(ctx context.Context, in MarkCostAlertEventExpectedInput) (*costfluent.CostAlertEventMarkedExpected, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.MarkCostAlertEventExpected(ctx, ws, in.CostAlertID, in.EventID, in.Note)
}

// DashboardContextArg is what a dashboard lends its report widgets. Naming any of it replaces all
// three, so a member left out is cleared; clear_context clears them on purpose.
type DashboardContextArg struct {
	ComparisonMode string   `json:"comparison_mode,omitempty" jsonschema:"what report widgets without their own compare with: previousPeriod or samePeriodLastYear"`
	ContextGroupBy []string `json:"context_group_by,omitempty" jsonschema:"what widgets with use_dashboard_grouping group by, up to four slots such as ServiceName or Tag:<key>"`
	Amount         string   `json:"amount,omitempty" jsonschema:"the cost report widgets read: billed, effective, list or contracted"`
}

// dashboardContext is the context the arguments name, an empty one when clear is set, or nil to
// leave it as it is.
func (a DashboardContextArg) dashboardContext(clear bool) *costfluent.DashboardContext {
	if clear {
		return &costfluent.DashboardContext{}
	}
	if a.ComparisonMode == "" && len(a.ContextGroupBy) == 0 && a.Amount == "" {
		return nil
	}
	return &costfluent.DashboardContext{
		ComparisonMode: optional(a.ComparisonMode), GroupBy: groupings(a.ContextGroupBy), Amount: optional(a.Amount),
	}
}

type CreateDashboardInput struct {
	WorkspaceArg
	Title string `json:"title" jsonschema:"the dashboard's title"`
	DateRange
	DateBin     string   `json:"date_bin,omitempty" jsonschema:"hour, day, week, month, quarter or cumulative"`
	Description string   `json:"description,omitempty" jsonschema:"what it is for, in plain text"`
	Tags        []string `json:"tags,omitempty" jsonschema:"labels to find it by"`
	OwnerID     string   `json:"owner_id,omitempty" jsonschema:"the member answerable for it, as list_users names them"`
	DashboardContextArg
}

func (h *handlers) createDashboard(ctx context.Context, in CreateDashboardInput) (*costfluent.Dashboard, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.CreateDashboard(ctx, &costfluent.CreateDashboardInput{
		WorkspaceID: ws, Title: in.Title, DateInterval: optional(in.DateInterval), DateBin: optional(in.DateBin),
		StartDate: optional(in.StartDate), EndDate: optional(in.EndDate),
		Description: optional(in.Description), Tags: in.Tags, OwnerID: optional(in.OwnerID),
		Context: in.dashboardContext(false),
	})
}

// WidgetOptionsArg is a report widget's own settings; each one given replaces the widget's.
type WidgetOptionsArg struct {
	Palette              string `json:"palette,omitempty" jsonschema:"default, vivid, muted or monochrome"`
	RangeInterval        string `json:"range_interval,omitempty" jsonschema:"the widget's own window, such as last12Months; custom takes range_start_date and range_end_date"`
	RangeStartDate       string `json:"range_start_date,omitempty" jsonschema:"YYYY-MM-DD"`
	RangeEndDate         string `json:"range_end_date,omitempty" jsonschema:"YYYY-MM-DD"`
	RangeBin             string `json:"range_bin,omitempty" jsonschema:"hour, day, week, month, quarter or cumulative"`
	RangeComparison      string `json:"range_comparison,omitempty" jsonschema:"previousPeriod or samePeriodLastYear"`
	UseDashboardGrouping *bool  `json:"use_dashboard_grouping,omitempty" jsonschema:"group by the dashboard's context_group_by in place of the report's grouping"`
	// A table widget's layout; any member given replaces the widget's whole table, so give every
	// one to keep.
	TableView              string `json:"table_view,omitempty" jsonschema:"table view: group, period or rows"`
	TableSort              string `json:"table_sort,omitempty" jsonschema:"group view sort: cost, change, changePercent or name"`
	TableDirection         string `json:"table_direction,omitempty" jsonschema:"ascending or descending"`
	TableHideEmptyRows     *bool  `json:"table_hide_empty_rows,omitempty" jsonschema:"group view: drop groups without cost"`
	TableTop               *int   `json:"table_top,omitempty" jsonschema:"group view: groups shown, 1 to 100, the rest as Other"`
	TableDecimals          *int   `json:"table_decimals,omitempty" jsonschema:"decimals, 0 to 4"`
	TableShowPreviousCost  *bool  `json:"table_show_previous_cost,omitempty" jsonschema:"group view: previous cost column"`
	TableShowChange        *bool  `json:"table_show_change,omitempty" jsonschema:"group view: change column"`
	TableShowChangePercent *bool  `json:"table_show_change_percent,omitempty" jsonschema:"group view: change % column"`
}

// widgetOptions are the options the arguments set, or nil when they set none. A range given in any
// member replaces the widget's whole range.
func (a WidgetOptionsArg) widgetOptions() *costfluent.WidgetOptions {
	var options costfluent.WidgetOptions
	options.Palette = optional(a.Palette)
	options.UseDashboardGrouping = a.UseDashboardGrouping
	if a.RangeInterval != "" || a.RangeStartDate != "" || a.RangeEndDate != "" || a.RangeBin != "" || a.RangeComparison != "" {
		options.Range = &costfluent.WidgetRange{
			DateInterval: optional(a.RangeInterval), StartDate: optional(a.RangeStartDate), EndDate: optional(a.RangeEndDate),
			DateBin: optional(a.RangeBin), ComparisonMode: optional(a.RangeComparison),
		}
	}
	table := costfluent.WidgetTableOptions{
		View: optional(a.TableView), Sort: optional(a.TableSort), Direction: optional(a.TableDirection),
		HideEmptyRows: a.TableHideEmptyRows, Top: a.TableTop, Decimals: a.TableDecimals, ShowPreviousCost: a.TableShowPreviousCost,
		ShowChange: a.TableShowChange, ShowChangePercent: a.TableShowChangePercent,
	}
	if !reflect.ValueOf(table).IsZero() {
		options.Table = &table
	}
	if reflect.ValueOf(options).IsZero() {
		return nil
	}
	return &options
}

// A widget placed without a position goes below the others at the size the console gives a new
// one: half of the dashboard's 12 columns, 4 rows high.
const (
	newWidgetWidth  = 6
	newWidgetHeight = 4
)

var errPartialPosition = errors.New("give column, row, width and height together, or none of them to place the widget below the others")

type AddDashboardWidgetInput struct {
	DashboardID string `json:"dashboard_id" jsonschema:"the dashboard to add the widget to"`
	WorkspaceArg
	Title        string `json:"title" jsonschema:"the widget's title"`
	Type         string `json:"type,omitempty" jsonschema:"costReport (the default) for a saved report, budget for a budget's standing, or text"`
	CostReportID string `json:"cost_report_id,omitempty" jsonschema:"the saved report a costReport widget draws, as list_cost_reports names it"`
	BudgetID     string `json:"budget_id,omitempty" jsonschema:"the budget a budget widget shows, as list_budgets names it"`
	Display      string `json:"display,omitempty" jsonschema:"how a costReport widget draws its report: chart, table or kpi"`
	Content      string `json:"content,omitempty" jsonschema:"a text widget's words, at most 10,000 characters"`
	Column       *int   `json:"column,omitempty" jsonschema:"the widget's first column, from 0 of the dashboard's 12"`
	Row          *int   `json:"row,omitempty" jsonschema:"the widget's first row, from 0"`
	Width        *int   `json:"width,omitempty" jsonschema:"the widget's width in columns, 1 to 12"`
	Height       *int   `json:"height,omitempty" jsonschema:"the widget's height in rows"`
	WidgetOptionsArg
}

func (h *handlers) addDashboardWidget(ctx context.Context, in AddDashboardWidgetInput) (*costfluent.Widget, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	var position costfluent.WidgetPosition
	switch given := []*int{in.Column, in.Row, in.Width, in.Height}; {
	case !slices.Contains(given, nil):
		position = costfluent.WidgetPosition{X: *in.Column, Y: *in.Row, W: *in.Width, H: *in.Height}
	case slices.ContainsFunc(given, func(p *int) bool { return p != nil }):
		return nil, errPartialPosition
	default:
		dashboard, err := h.client.GetDashboard(ctx, ws, in.DashboardID)
		if err != nil {
			return nil, err
		}
		below := 0
		for _, w := range dashboard.Widgets {
			below = max(below, w.Position.Y+w.Position.H)
		}
		position = costfluent.WidgetPosition{X: 0, Y: below, W: newWidgetWidth, H: newWidgetHeight}
	}
	return h.client.CreateDashboardWidget(ctx, ws, in.DashboardID, &costfluent.CreateDashboardWidgetInput{
		Type: in.Type, CostReportID: optional(in.CostReportID), BudgetID: optional(in.BudgetID), Display: optional(in.Display),
		Content: optional(in.Content), Title: in.Title, Position: position, Options: in.widgetOptions(),
	})
}

type AcknowledgeAnomalyInput struct {
	AnomalyID string `json:"anomaly_id" jsonschema:"the anomaly to acknowledge, as list_anomalies names it"`
}

func (h *handlers) acknowledgeAnomaly(ctx context.Context, in AcknowledgeAnomalyInput) (Changed, error) {
	if err := h.client.AcknowledgeAnomaly(ctx, in.AnomalyID); err != nil {
		return Changed{}, err
	}
	return Changed{ID: in.AnomalyID, Status: "acknowledged"}, nil
}

// The statuses set_savings_item_status sets. Verified is the measurement's to set, and withdrawn
// the finding's source's, so neither is offered.
const (
	savingsAccepted    = "accepted"
	savingsImplemented = "implemented"
	savingsRejected    = "rejected"
)

var (
	errUnknownSavingsStatus = errors.New("status is accepted, implemented or rejected")
	errRejectionReason      = errors.New("rejecting a finding needs a reason, and only rejecting takes one")
)

type SetSavingsItemStatusInput struct {
	SavingsItemID string `json:"savings_item_id" jsonschema:"the finding, as list_savings_items names it"`
	WorkspaceArg
	Status string `json:"status" jsonschema:"accepted (the workspace will act on an open finding), implemented (an accepted finding's change was made) or rejected (declined, with a reason)"`
	Reason string `json:"reason,omitempty" jsonschema:"why the finding is declined, at most 1,000 characters; given when status is rejected and only then"`
}

func (h *handlers) setSavingsItemStatus(ctx context.Context, in SetSavingsItemStatusInput) (Changed, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Changed{}, err
	}
	if !slices.Contains([]string{savingsAccepted, savingsImplemented, savingsRejected}, in.Status) {
		return Changed{}, errUnknownSavingsStatus
	}
	if (in.Status == savingsRejected) != (strings.TrimSpace(in.Reason) != "") {
		return Changed{}, errRejectionReason
	}
	switch in.Status {
	case savingsAccepted:
		err = h.client.AcceptSavingsItem(ctx, ws, in.SavingsItemID)
	case savingsImplemented:
		err = h.client.ImplementSavingsItem(ctx, ws, in.SavingsItemID)
	default:
		err = h.client.RejectSavingsItem(ctx, ws, in.SavingsItemID, in.Reason)
	}
	if err != nil {
		return Changed{}, err
	}
	return Changed{ID: in.SavingsItemID, Status: in.Status}, nil
}

type AssignSavingsItemOwnerInput struct {
	SavingsItemID string `json:"savings_item_id" jsonschema:"the finding, as list_savings_items names it"`
	WorkspaceArg
	Owner string `json:"owner" jsonschema:"who acts on the finding, free text such as a team or a person, at most 200 characters"`
}

func (h *handlers) assignSavingsItemOwner(ctx context.Context, in AssignSavingsItemOwnerInput) (*costfluent.SavingsItem, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.AssignSavingsItemOwner(ctx, ws, in.SavingsItemID, in.Owner)
}

// SegmentFields are a segment's owner and cost centre, or a shared one's label and split.
type SegmentFields struct {
	TeamID       string           `json:"team_id,omitempty" jsonschema:"the owning team's ID; or team_label"`
	TeamLabel    string           `json:"team_label,omitempty" jsonschema:"the owner's name where no team is set up"`
	Product      string           `json:"product,omitempty" jsonschema:"the product it is for"`
	CostCentre   string           `json:"cost_centre,omitempty" jsonschema:"the cost centre it charges"`
	Label        *string          `json:"label,omitempty" jsonschema:"a shared segment's name"`
	SplitMethod  string           `json:"split_method,omitempty" jsonschema:"a shared segment's split: proportional, even or percent"`
	SplitTargets []SplitTargetArg `json:"split_targets,omitempty" jsonschema:"the direct segments an even or percent split shares to"`
}

// SplitTargetArg is one direct segment a split gives a share to.
type SplitTargetArg struct {
	SegmentID string   `json:"segment_id" jsonschema:"a direct segment of the workspace"`
	Percent   *float64 `json:"percent,omitempty" jsonschema:"a percent split's share, above 0 and at most 100"`
}

func (f SegmentFields) split() *costfluent.SegmentSplit {
	if f.SplitMethod == "" && f.SplitTargets == nil {
		return nil
	}
	split := &costfluent.SegmentSplit{Method: f.SplitMethod}
	for _, t := range f.SplitTargets {
		split.Targets = append(split.Targets, costfluent.SegmentSplitTarget{SegmentID: t.SegmentID, Percent: t.Percent})
	}
	return split
}

type CreateSegmentInput struct {
	WorkspaceArg
	IsShared bool `json:"is_shared,omitempty" jsonschema:"true for a shared pool, which takes label and split, not an owner"`
	SegmentFields
}

func (h *handlers) createSegment(ctx context.Context, in CreateSegmentInput) (*costfluent.Segment, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	label := ""
	if in.Label != nil {
		label = *in.Label
	}
	return h.client.CreateSegment(ctx, &costfluent.CreateSegmentInput{
		WorkspaceID: ws, TeamID: optional(in.TeamID), TeamLabel: optional(in.TeamLabel), Product: in.Product, CostCentre: in.CostCentre,
		IsShared: in.IsShared, Label: label, Split: in.split(),
	})
}

type UpdateSegmentInput struct {
	SegmentID string `json:"segment_id" jsonschema:"the segment to change, as list_segments names it"`
	WorkspaceArg
	SegmentFields
}

func (h *handlers) updateSegment(ctx context.Context, in UpdateSegmentInput) (*costfluent.Segment, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	input := &costfluent.UpdateSegmentInput{
		TeamID: optional(in.TeamID), TeamLabel: optional(in.TeamLabel), Product: in.Product, CostCentre: in.CostCentre,
		Label: in.Label, Split: in.split(),
	}
	if reflect.ValueOf(*input).IsZero() {
		return nil, errNothingToChange
	}
	return h.client.UpdateSegment(ctx, ws, in.SegmentID, input)
}

// defaultRulePriority is the priority a rule takes when the call names none, the API's own
// default for a preview, so a created rule ranks where its preview ranked it.
const defaultRulePriority = 100

type CreateAllocationRuleInput struct {
	Name      string `json:"name" jsonschema:"the rule's name"`
	Filter    string `json:"filter" jsonschema:"a cost filter (CQL), such as costs.provider = 'aws' AND costs.service = 'AmazonEC2'"`
	SegmentID string `json:"segment_id" jsonschema:"the segment it allocates them to, as list_segments names it"`
	Priority  *int   `json:"priority,omitempty" jsonschema:"its place among the saved rules, lower first; 100 when omitted"`
	IsEnabled bool   `json:"is_enabled,omitempty" jsonschema:"true to move cost at once; a draft otherwise"`
	WorkspaceArg
}

func (h *handlers) createAllocationRule(ctx context.Context, in CreateAllocationRuleInput) (*costfluent.AllocationRule, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	priority := defaultRulePriority
	if in.Priority != nil {
		priority = *in.Priority
	}
	return h.client.CreateAllocationRule(ctx, &costfluent.CreateAllocationRuleInput{
		WorkspaceID: ws, Name: in.Name, Priority: priority, Filter: in.Filter, SegmentID: in.SegmentID, IsEnabled: in.IsEnabled,
	})
}

type UpdateAllocationRuleInput struct {
	AllocationRuleID string `json:"allocation_rule_id" jsonschema:"the rule to change, as list_allocation_rules names it"`
	Name             string `json:"name,omitempty" jsonschema:"the rule's new name"`
	Filter           string `json:"filter,omitempty" jsonschema:"a cost filter (CQL), such as costs.provider = 'aws' AND costs.service = 'AmazonEC2'"`
	SegmentID        string `json:"segment_id,omitempty" jsonschema:"the segment it allocates to instead"`
	Priority         *int   `json:"priority,omitempty" jsonschema:"its new place, lower first"`
	IsEnabled        *bool  `json:"is_enabled,omitempty" jsonschema:"true to enable it, false to make it a draft again"`
	WorkspaceArg
}

func (h *handlers) updateAllocationRule(ctx context.Context, in UpdateAllocationRuleInput) (*costfluent.AllocationRule, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if in.Name == "" && in.Filter == "" && in.SegmentID == "" && in.Priority == nil && in.IsEnabled == nil {
		return nil, errNothingToChange
	}
	input := &costfluent.UpdateAllocationRuleInput{Name: in.Name, Filter: in.Filter, SegmentID: in.SegmentID}
	if in.Priority != nil {
		input.Priority = *in.Priority
	}
	if in.IsEnabled != nil {
		input.IsEnabled = *in.IsEnabled
	}
	if in.Name == "" || in.Filter == "" || in.SegmentID == "" || in.Priority == nil || in.IsEnabled == nil {
		// The PUT replaces the rule and the SDK sends every field, so what the call does not name
		// goes back as the rule holds it. No single-rule read exists, so the list is the read.
		rules, err := h.client.ListAllocationRules(ctx, ws)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(rules, func(r costfluent.AllocationRule) bool { return r.ID == in.AllocationRuleID })
		if i < 0 {
			return nil, fmt.Errorf("the workspace has no allocation rule %s; list_allocation_rules names its rules", in.AllocationRuleID)
		}
		held := rules[i]
		input.Name = cmp.Or(input.Name, held.Name)
		input.Filter = cmp.Or(input.Filter, held.Filter)
		input.SegmentID = cmp.Or(input.SegmentID, held.SegmentID)
		if in.Priority == nil {
			input.Priority = held.Priority
		}
		if in.IsEnabled == nil {
			input.IsEnabled = held.IsEnabled
		}
	}
	return h.client.UpdateAllocationRule(ctx, ws, in.AllocationRuleID, input)
}

type ReorderAllocationRulesInput struct {
	RuleIDs []string `json:"rule_ids" jsonschema:"every rule of the workspace once, first applied first"`
	WorkspaceArg
}

// AllocationRules is a workspace's rules in the order they apply.
type AllocationRules struct {
	Rules []costfluent.AllocationRule `json:"rules"`
}

func (h *handlers) reorderAllocationRules(ctx context.Context, in ReorderAllocationRulesInput) (AllocationRules, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return AllocationRules{}, err
	}
	rules, err := h.client.ReorderAllocationRules(ctx, &costfluent.ReorderAllocationRulesInput{WorkspaceID: ws, RuleIDs: in.RuleIDs})
	if err != nil {
		return AllocationRules{}, err
	}
	return AllocationRules{Rules: rules}, nil
}

type CreateVirtualTagInput struct {
	VirtualTagDefinition
	Description  string `json:"description,omitempty" jsonschema:"what the tag is for"`
	DefaultValue string `json:"default_value,omitempty" jsonschema:"the value of cost nothing else gives one"`
	WorkspaceArg
}

func (h *handlers) createVirtualTag(ctx context.Context, in CreateVirtualTagInput) (*costfluent.VirtualTag, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	keys := in.CollapsedTagKeys
	if keys == nil {
		keys = []string{}
	}
	return h.client.CreateVirtualTag(ctx, &costfluent.CreateVirtualTagInput{
		WorkspaceID: ws, Key: in.Key, Description: optional(in.Description), DefaultValue: optional(in.DefaultValue),
		CollapsedTagKeys: keys, Rules: in.rules(), ValueMap: in.valueMap(),
	})
}

type UpdateVirtualTagInput struct {
	VirtualTagID     string              `json:"virtual_tag_id" jsonschema:"the tag to change, as list_virtual_tags names it"`
	Key              string              `json:"key,omitempty" jsonschema:"the tag's new key"`
	Description      string              `json:"description,omitempty" jsonschema:"what the tag is for"`
	DefaultValue     string              `json:"default_value,omitempty" jsonschema:"the value of cost nothing else gives one"`
	CollapsedTagKeys []string            `json:"collapsed_tag_keys,omitempty" jsonschema:"provider tag keys read first, in order, replacing the tag's"`
	AddRules         []VirtualTagRuleArg `json:"add_rules,omitempty" jsonschema:"rules to try after the tag's own, in order"`
	WorkspaceArg
}

func (h *handlers) updateVirtualTag(ctx context.Context, in UpdateVirtualTagInput) (*costfluent.VirtualTag, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	input := &costfluent.UpdateVirtualTagInput{
		WorkspaceID: ws, Key: optional(in.Key), Description: optional(in.Description), DefaultValue: optional(in.DefaultValue),
	}
	if in.CollapsedTagKeys != nil {
		input.CollapsedTagKeys = &in.CollapsedTagKeys
	}
	if in.Key == "" && in.Description == "" && in.DefaultValue == "" && in.CollapsedTagKeys == nil && len(in.AddRules) == 0 {
		return nil, errNothingToChange
	}
	var opts []costfluent.RequestOption
	if len(in.AddRules) > 0 {
		// A rules list replaces the tag's, so it goes with every rule the tag holds, then the new
		// ones, under the version read: a tag changed in between is refused, not overwritten.
		current, err := h.client.GetVirtualTag(ctx, ws, in.VirtualTagID)
		if err != nil {
			return nil, err
		}
		rules := slices.Clone(current.Rules)
		for _, r := range in.AddRules {
			rules = append(rules, costfluent.VirtualTagRule{Value: r.Value, Filter: r.Filter})
		}
		input.Rules = &rules
		opts = append(opts, costfluent.IfMatch(current.ETag))
	}
	return h.client.UpdateVirtualTag(ctx, in.VirtualTagID, input, opts...)
}

type CreateCostReportSubscriptionInput struct {
	CostReportID string   `json:"cost_report_id" jsonschema:"the saved report it delivers, as list_cost_reports names it"`
	Name         string   `json:"name" jsonschema:"the subscription's name"`
	ScheduleType string   `json:"schedule_type" jsonschema:"daily, weekdays, weekly, monthly or onDemand"`
	DeliveryHour *int     `json:"delivery_hour,omitempty" jsonschema:"the hour it sends, 0 to 23"`
	TimeZone     string   `json:"time_zone,omitempty" jsonschema:"an IANA time zone, such as Europe/Berlin"`
	AppIDs       []string `json:"app_ids" jsonschema:"the channels it delivers to, as list_delivery_channels names them"`
	ScheduleDayArgs
	Blocks []SubscriptionBlockArg `json:"blocks,omitempty" jsonschema:"the message's sections in order; the fixed summary, top groups and alerts when omitted"`
	WorkspaceArg
}

// ScheduleDayArgs are the day a weekly or monthly subscription sends on; the API refuses a day its
// schedule type does not take.
type ScheduleDayArgs struct {
	DayOfWeek   string `json:"day_of_week,omitempty" jsonschema:"weekly: the weekday (monday when never set); monthly: week_of_month's weekday"`
	DayOfMonth  *int   `json:"day_of_month,omitempty" jsonschema:"monthly: the day, 1 to 28 (the 1st when never set)"`
	WeekOfMonth string `json:"week_of_month,omitempty" jsonschema:"monthly instead of day_of_month: first, second, third, fourth or last, with day_of_week"`
}

// SubscriptionBlockArg is one section of a delivery; each kind takes only its own options.
type SubscriptionBlockArg struct {
	Kind       string   `json:"kind" jsonschema:"summary, topGroups, changes, alerts, text or divider"`
	Limit      *int     `json:"limit,omitempty" jsonschema:"topGroups or changes: rows, 5 to 50"`
	GroupBy    []string `json:"group_by,omitempty" jsonschema:"changes: one to three groupings, as group_by elsewhere"`
	MinAmount  string   `json:"min_amount,omitempty" jsonschema:"changes: the smallest movement kept, in the report's currency"`
	MinPercent string   `json:"min_percent,omitempty" jsonschema:"changes: the smallest movement kept, a percent"`
	Direction  string   `json:"direction,omitempty" jsonschema:"changes: both, increases or decreases"`
	Layout     string   `json:"layout,omitempty" jsonschema:"changes: tree or table"`
	Text       string   `json:"text,omitempty" jsonschema:"text: up to 1,000 characters; {report}, {subscription}, {period}, {total}, {change} and {dataThrough} are filled in"`
}

func subscriptionBlocks(args []SubscriptionBlockArg) []costfluent.CostReportSubscriptionBlock {
	blocks := make([]costfluent.CostReportSubscriptionBlock, 0, len(args))
	for _, b := range args {
		block := costfluent.CostReportSubscriptionBlock{Kind: b.Kind, Limit: b.Limit, MinAmount: optionalDecimal(b.MinAmount),
			MinPercent: optionalDecimal(b.MinPercent), Direction: b.Direction, Layout: b.Layout, Text: b.Text}
		if len(b.GroupBy) > 0 {
			block.GroupBy = groupings(b.GroupBy)
		}
		blocks = append(blocks, block)
	}
	return blocks
}

func (h *handlers) createCostReportSubscription(ctx context.Context, in CreateCostReportSubscriptionInput) (*costfluent.CostReportSubscription, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.CreateCostReportSubscription(ctx, &costfluent.CreateCostReportSubscriptionInput{
		WorkspaceID: ws, CostReportID: in.CostReportID, Name: in.Name, ScheduleType: in.ScheduleType,
		DeliveryHour: in.DeliveryHour, TimeZone: in.TimeZone, AppIDs: in.AppIDs,
		DayOfWeek: in.DayOfWeek, DayOfMonth: in.DayOfMonth, WeekOfMonth: in.WeekOfMonth, Blocks: subscriptionBlocks(in.Blocks),
	})
}

type UpdateCostReportSubscriptionInput struct {
	SubscriptionID string   `json:"subscription_id" jsonschema:"the subscription to change, as list_cost_report_subscriptions names it"`
	Name           string   `json:"name,omitempty" jsonschema:"its new name"`
	ScheduleType   string   `json:"schedule_type,omitempty" jsonschema:"daily, weekdays, weekly, monthly or onDemand"`
	DeliveryHour   *int     `json:"delivery_hour,omitempty" jsonschema:"the hour it sends, 0 to 23"`
	TimeZone       string   `json:"time_zone,omitempty" jsonschema:"an IANA time zone, such as Europe/Berlin"`
	AddAppIDs      []string `json:"add_app_ids,omitempty" jsonschema:"channels added beside its own"`
	ScheduleDayArgs
	Blocks      []SubscriptionBlockArg `json:"blocks,omitempty" jsonschema:"the message's sections in order, replacing its own; kept when omitted"`
	ClearBlocks bool                   `json:"clear_blocks,omitempty" jsonschema:"returns the message to the fixed summary, top groups and alerts"`
	WorkspaceArg
}

var errBlocksAndClear = errors.New("blocks and clear_blocks contradict each other: name new blocks or clear them, not both")

func (h *handlers) updateCostReportSubscription(ctx context.Context, in UpdateCostReportSubscriptionInput) (*costfluent.CostReportSubscription, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if in.ClearBlocks && len(in.Blocks) > 0 {
		return nil, errBlocksAndClear
	}
	input := &costfluent.UpdateCostReportSubscriptionInput{
		Name: optional(in.Name), ScheduleType: optional(in.ScheduleType), DeliveryHour: in.DeliveryHour, TimeZone: optional(in.TimeZone),
		DayOfWeek: optional(in.DayOfWeek), DayOfMonth: in.DayOfMonth, WeekOfMonth: optional(in.WeekOfMonth),
	}
	// Blocks left out stay as stored; an empty list, which clear_blocks sends, returns the fixed body.
	if len(in.Blocks) > 0 || in.ClearBlocks {
		blocks := subscriptionBlocks(in.Blocks)
		input.Blocks = &blocks
	}
	if reflect.ValueOf(*input).IsZero() && len(in.AddAppIDs) == 0 {
		return nil, errNothingToChange
	}
	input.WorkspaceID = ws
	var opts []costfluent.RequestOption
	if len(in.AddAppIDs) > 0 {
		// The API replaces a subscription's channels with the list an update sends, so the list
		// goes with every channel it holds: one the call does not name is never removed.
		current, err := h.client.GetCostReportSubscription(ctx, ws, in.SubscriptionID)
		if err != nil {
			return nil, err
		}
		apps := withoutRepeats(slices.Clone(current.AppIDs), in.AddAppIDs)
		input.AppIDs = &apps
		opts = append(opts, costfluent.IfMatch(current.ETag))
	}
	return h.client.UpdateCostReportSubscription(ctx, in.SubscriptionID, input, opts...)
}

func (h *handlers) sendCostReportSubscriptionNow(ctx context.Context, in CostReportSubscriptionInput) (*costfluent.CostReportSubscription, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.SendCostReportSubscriptionNow(ctx, ws, in.SubscriptionID)
}

type ResendCostReportSubscriptionRunInput struct {
	SubscriptionID string   `json:"subscription_id" jsonschema:"the subscription, as list_cost_report_subscriptions names it"`
	RunID          string   `json:"run_id" jsonschema:"the run, as list_cost_report_subscription_runs names it"`
	AppIDs         []string `json:"app_ids,omitempty" jsonschema:"only these channels; every failed delivery when omitted"`
	WorkspaceArg
}

func (h *handlers) resendCostReportSubscriptionRun(
	ctx context.Context, in ResendCostReportSubscriptionRunInput,
) (*costfluent.CostReportSubscriptionRunResent, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.ResendCostReportSubscriptionRun(ctx, ws, in.SubscriptionID, in.RunID, in.AppIDs)
}

type SetTeamDefaultDashboardInput struct {
	TeamID      string `json:"team_id" jsonschema:"the team, as list_teams names it"`
	DashboardID string `json:"dashboard_id,omitempty" jsonschema:"the workspace's dashboard its members open, as list_dashboards names it"`
	Clear       bool   `json:"clear,omitempty" jsonschema:"removes the team's default dashboard instead"`
	WorkspaceArg
}

var errDashboardOrClear = errors.New("name dashboard_id, or clear to remove the team's default dashboard: one of the two")

func (h *handlers) setTeamDefaultDashboard(ctx context.Context, in SetTeamDefaultDashboardInput) (*costfluent.TeamWorkspaceAccess, error) {
	if (in.DashboardID != "") == in.Clear {
		return nil, errDashboardOrClear
	}
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	var dashboard *string
	if !in.Clear {
		dashboard = &in.DashboardID
	}
	return h.client.SetTeamDefaultDashboard(ctx, in.TeamID, ws, dashboard)
}

type CostReportSubscriptionInput struct {
	SubscriptionID string `json:"subscription_id" jsonschema:"the subscription, as list_cost_report_subscriptions names it"`
	WorkspaceArg
}

func (h *handlers) activateCostReportSubscription(ctx context.Context, in CostReportSubscriptionInput) (Changed, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Changed{}, err
	}
	if err := h.client.ActivateCostReportSubscription(ctx, ws, in.SubscriptionID); err != nil {
		return Changed{}, err
	}
	return Changed{ID: in.SubscriptionID, Status: "active"}, nil
}

func (h *handlers) deactivateCostReportSubscription(ctx context.Context, in CostReportSubscriptionInput) (Changed, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return Changed{}, err
	}
	if err := h.client.DeactivateCostReportSubscription(ctx, ws, in.SubscriptionID); err != nil {
		return Changed{}, err
	}
	return Changed{ID: in.SubscriptionID, Status: "inactive"}, nil
}

type UpdateDashboardInput struct {
	DashboardID string `json:"dashboard_id" jsonschema:"the dashboard to change, as list_dashboards names it"`
	WorkspaceArg
	Title       string `json:"title,omitempty" jsonschema:"its new title"`
	Description string `json:"description,omitempty" jsonschema:"what it is for"`
	DateRange
	DateBin string   `json:"date_bin,omitempty" jsonschema:"hour, day, week, month, quarter or cumulative"`
	Tags    []string `json:"tags,omitempty" jsonschema:"labels to find it by, replacing its own"`
	OwnerID string   `json:"owner_id,omitempty" jsonschema:"the member answerable for it, as list_users names them"`
	DashboardContextArg
	ClearContext bool `json:"clear_context,omitempty" jsonschema:"clears comparison_mode, context_group_by and amount"`
}

func (h *handlers) updateDashboard(ctx context.Context, in UpdateDashboardInput) (*costfluent.Dashboard, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	input := &costfluent.UpdateDashboardInput{
		Title: optional(in.Title), Description: optional(in.Description), DateInterval: optional(in.DateInterval),
		StartDate: optional(in.StartDate), EndDate: optional(in.EndDate), DateBin: optional(in.DateBin),
		OwnerID: optional(in.OwnerID), Context: in.dashboardContext(in.ClearContext),
	}
	if len(in.Tags) > 0 {
		input.Tags = &in.Tags
	}
	if reflect.ValueOf(*input).IsZero() {
		return nil, errNothingToChange
	}
	return h.client.UpdateDashboard(ctx, ws, in.DashboardID, input)
}

type UpdateDashboardWidgetInput struct {
	DashboardID string `json:"dashboard_id" jsonschema:"the widget's dashboard"`
	WidgetID    string `json:"widget_id" jsonschema:"the widget to change, as list_dashboards names it"`
	WorkspaceArg
	Title   string `json:"title,omitempty" jsonschema:"its new title"`
	Display string `json:"display,omitempty" jsonschema:"a report widget's drawing: chart, table or kpi"`
	Content string `json:"content,omitempty" jsonschema:"a text widget's words, at most 10,000 characters"`
	Column  *int   `json:"column,omitempty" jsonschema:"its first column, from 0 of the dashboard's 12"`
	Row     *int   `json:"row,omitempty" jsonschema:"its first row, from 0"`
	Width   *int   `json:"width,omitempty" jsonschema:"its width in columns, 1 to 12"`
	Height  *int   `json:"height,omitempty" jsonschema:"its height in rows"`
	WidgetOptionsArg
}

func (h *handlers) updateDashboardWidget(ctx context.Context, in UpdateDashboardWidgetInput) (*costfluent.Widget, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	input := &costfluent.UpdateDashboardWidgetInput{
		Title: optional(in.Title), Display: optional(in.Display), Content: optional(in.Content), Options: in.widgetOptions(),
	}
	switch given := []*int{in.Column, in.Row, in.Width, in.Height}; {
	case !slices.Contains(given, nil):
		input.Position = &costfluent.WidgetPosition{X: *in.Column, Y: *in.Row, W: *in.Width, H: *in.Height}
	case slices.ContainsFunc(given, func(p *int) bool { return p != nil }):
		return nil, errPartialPosition
	}
	if reflect.ValueOf(*input).IsZero() {
		return nil, errNothingToChange
	}
	return h.client.UpdateDashboardWidget(ctx, ws, in.DashboardID, in.WidgetID, input)
}

type SetDefaultDashboardInput struct {
	DashboardID string `json:"dashboard_id" jsonschema:"the dashboard, as list_dashboards names it"`
	IsDefault   bool   `json:"is_default" jsonschema:"true to open the workspace on it, false to stop that"`
	WorkspaceArg
}

func (h *handlers) setDefaultDashboard(ctx context.Context, in SetDefaultDashboardInput) (*costfluent.Dashboard, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.SetDashboardDefault(ctx, ws, in.DashboardID, in.IsDefault)
}

type SetDashboardSavedFilterInput struct {
	DashboardID   string `json:"dashboard_id" jsonschema:"the dashboard, as list_dashboards names it"`
	SavedFilterID string `json:"saved_filter_id,omitempty" jsonschema:"the saved filter to attach; none detaches the attached one"`
	WorkspaceArg
}

func (h *handlers) setDashboardSavedFilter(ctx context.Context, in SetDashboardSavedFilterInput) (*costfluent.Dashboard, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.SetDashboardSavedFilter(ctx, ws, in.DashboardID, optional(in.SavedFilterID))
}

type UpdateAnnotationInput struct {
	AnnotationID  string   `json:"annotation_id" jsonschema:"the note to change, as list_annotations names it"`
	Date          string   `json:"date,omitempty" jsonschema:"the day it stands on, YYYY-MM-DD"`
	Text          string   `json:"text,omitempty" jsonschema:"the note, at most 1,000 characters"`
	CostReportIDs []string `json:"cost_report_ids,omitempty" jsonschema:"the saved reports it stands on instead, one to ten"`
	Category      string   `json:"category,omitempty" jsonschema:"what it is about: business, technical or provider"`
	ClearCategory bool     `json:"clear_category,omitempty" jsonschema:"takes its category off"`
	WorkspaceArg
}

func (h *handlers) updateAnnotation(ctx context.Context, in UpdateAnnotationInput) (*costfluent.Annotation, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if in.Date == "" && in.Text == "" && in.CostReportIDs == nil && in.Category == "" && !in.ClearCategory {
		return nil, errNothingToChange
	}
	// The PUT replaces a note's date, text and reports, so what the call does not name goes back as
	// the note holds it, under the version read: a note changed in between is refused, not overwritten.
	// The note's other fields, left out, keep theirs.
	current, err := h.client.GetAnnotation(ctx, ws, in.AnnotationID)
	if err != nil {
		return nil, err
	}
	input := &costfluent.UpdateAnnotationInput{Date: cmp.Or(in.Date, current.Date), CostReportIDs: in.CostReportIDs, Category: optional(in.Category), ClearCategory: in.ClearCategory}
	if in.Text != "" {
		input.Text = in.Text
	} else if current.Text != nil {
		input.Text = *current.Text
	}
	if input.CostReportIDs == nil {
		input.CostReportIDs = slices.Clone(current.CostReportIDs)
		if input.CostReportIDs == nil {
			input.CostReportIDs = []string{}
		}
	}
	return h.client.UpdateAnnotation(ctx, ws, in.AnnotationID, input, costfluent.IfMatch(current.ETag))
}

type AnnotationInput struct {
	AnnotationID string `json:"annotation_id" jsonschema:"the note, as list_annotations names it"`
	WorkspaceArg
}

func (h *handlers) resolveAnnotation(ctx context.Context, in AnnotationInput) (*costfluent.Annotation, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.ResolveAnnotation(ctx, ws, in.AnnotationID)
}

func (h *handlers) reopenAnnotation(ctx context.Context, in AnnotationInput) (*costfluent.Annotation, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.ReopenAnnotation(ctx, ws, in.AnnotationID)
}

// MetricValueArg is one value of a business metric, a day's or an hour's as the metric keeps them.
type MetricValueArg struct {
	Date   string            `json:"date" jsonschema:"the day, YYYY-MM-DD"`
	Hour   string            `json:"hour,omitempty" jsonschema:"only for a metric whose granularity is hour: the UTC hour on that day, such as 2026-12-01T14:00:00Z"`
	Amount string            `json:"amount" jsonschema:"the value, a decimal such as 1250.5"`
	Labels map[string]string `json:"labels,omitempty" jsonschema:"the metric's label values for this row"`
}

type ImportBusinessMetricValuesInput struct {
	BusinessMetricID string           `json:"business_metric_id" jsonschema:"the metric, as list_business_metrics names it"`
	Values           []MetricValueArg `json:"values" jsonschema:"the values, one per day, or hour, and labels"`
	WorkspaceArg
}

func (h *handlers) importBusinessMetricValues(ctx context.Context, in ImportBusinessMetricValuesInput) (*costfluent.BusinessMetricImport, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	// The API's own bound on a request's values holds, and its refusal reaches the assistant as its
	// error, so the bound is not repeated here.
	values := make([]costfluent.BusinessMetricValue, 0, len(in.Values))
	for i, v := range in.Values {
		amount, err := costfluent.ParseDecimal(v.Amount)
		if err != nil {
			return nil, fmt.Errorf("values[%d].amount %q is no decimal: %w", i, v.Amount, err)
		}
		value := costfluent.BusinessMetricValue{Date: v.Date, Amount: amount, Labels: v.Labels}
		if v.Hour != "" {
			hour, err := time.Parse(time.RFC3339, v.Hour)
			if err != nil {
				return nil, fmt.Errorf("values[%d].hour %q is no UTC hour such as 2026-12-01T14:00:00Z: %w", i, v.Hour, err)
			}
			value.Hour = &hour
		}
		values = append(values, value)
	}
	return h.client.ImportBusinessMetricValues(ctx, ws, in.BusinessMetricID, values)
}
