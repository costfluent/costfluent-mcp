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
		OccurredAt: occurredAt, AppliesTo: in.AppliesTo,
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

// ReportFields are a cost report's definition as a create or an update takes it. A field left out
// is the API's default on a create and the report's own on an update.
type ReportFields struct {
	ChartType string `json:"chart_type,omitempty" jsonschema:"line, bar, stackedBar, area, pie or table; a new report draws stackedBar"`
	DateBin   string `json:"date_bin,omitempty" jsonschema:"the period of each point: day, week, month, quarter, or cumulative for daily points that each carry the window's running total"`
	DateRange
	FilterArg
	GroupingArgs
	FolderID            string `json:"folder_id,omitempty" jsonschema:"the folder to file the report in"`
	Measure             string `json:"measure,omitempty" jsonschema:"what the report counts: cost, usage (consumed quantity) or count (distinct resources)"`
	Amortize            *bool  `json:"amortize,omitempty" jsonschema:"true for effective cost, false for billed"`
	Amount              string `json:"amount,omitempty" jsonschema:"billed, effective, list or contracted cost, over amortize"`
	IncludeCredits      *bool  `json:"include_credits,omitempty" jsonschema:"whether credits count"`
	IncludeRefunds      *bool  `json:"include_refunds,omitempty" jsonschema:"whether refunds count"`
	IncludeTax          *bool  `json:"include_tax,omitempty" jsonschema:"whether tax counts"`
	IncludeEstimates    *bool  `json:"include_estimates,omitempty" jsonschema:"whether the report shows the unbilled days of monthly-billed sources as an estimate"`
	ShowForecast        *bool  `json:"show_forecast,omitempty" jsonschema:"whether the chart shows a forecast"`
	CompareToLastPeriod *bool  `json:"compare_to_last_period,omitempty" jsonschema:"whether the report compares with the period before"`
}

// settingsGiven reports whether the call names any of the report's settings.
func (f ReportFields) settingsGiven() bool {
	return f.Measure != "" || f.Amount != "" || f.Amortize != nil || f.IncludeCredits != nil || f.IncludeRefunds != nil ||
		f.IncludeTax != nil || f.IncludeEstimates != nil || f.ShowForecast != nil || f.CompareToLastPeriod != nil
}

func (f ReportFields) settings() *costfluent.CostReportSettingsInput {
	if !f.settingsGiven() {
		return nil
	}
	return &costfluent.CostReportSettingsInput{
		Measure: f.Measure, Amount: f.Amount, Amortize: f.Amortize, IncludeCredits: f.IncludeCredits, IncludeRefunds: f.IncludeRefunds,
		IncludeTax: f.IncludeTax, IncludeEstimates: f.IncludeEstimates, ShowForecast: f.ShowForecast, CompareToLastPeriod: f.CompareToLastPeriod,
	}
}

// groupBy is the grouping the call names, or nil when it names none: an empty grouping asks the API
// for one total, which only a call that says so should get.
func (f ReportFields) groupBy() []costfluent.Grouping {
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
		EndDate: optional(in.EndDate), Filter: optional(in.Filter), GroupBy: in.groupBy(), Settings: in.settings(),
	})
}

type UpdateCostReportInput struct {
	CostReportID string `json:"cost_report_id" jsonschema:"the saved report to change, as list_cost_reports names it"`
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
		EndDate: optional(in.EndDate), Filter: optional(in.Filter), GroupBy: in.groupBy(), Settings: in.settings(),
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
		input.Settings.UnitCostMetricID = held.UnitCostMetricID
		input.Settings.UnitCostLabelFilter = held.UnitCostLabelFilter
		input.Settings.ComparisonStartDate = held.ComparisonStartDate
		input.Settings.ComparisonEndDate = held.ComparisonEndDate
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
	StartDate       string   `json:"start_date,omitempty" jsonschema:"the first day, YYYY-MM-DD"`
	IntervalCount   int      `json:"interval_count,omitempty" jsonschema:"how many interval units a period lasts; 1 when omitted"`
	IntervalUnit    string   `json:"interval_unit,omitempty" jsonschema:"day, week, month or year; month when omitted, so a quarter is 3 months"`
	Measure         string   `json:"measure,omitempty" jsonschema:"cost (the default) or usage, which counts usage_unit on cost_report_id's rows"`
	UsageUnit       string   `json:"usage_unit,omitempty" jsonschema:"the one usage unit a usage budget counts, such as Tokens"`
	CostReportID    string   `json:"cost_report_id,omitempty" jsonschema:"the saved report whose costs the budget measures, as list_cost_reports names it; the whole workspace when neither it nor segment_id is given"`
	SegmentID       string   `json:"segment_id,omitempty" jsonschema:"the allocation segment whose costs the budget measures"`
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
		SegmentID: optional(in.SegmentID), Alerts: alerts, AppIDs: in.AppIDs,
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
	AddAlertThresholds []string `json:"add_alert_thresholds,omitempty" jsonschema:"thresholds to add beside the budget's own, which all stay, each a whole percent of the period's amount from 1 to 200, held against the spend so far, or followed by :forecast to be held against the forecast for the period's end, which a usage budget refuses, such as 80 or 100:forecast"`
}

func (h *handlers) updateBudget(ctx context.Context, in UpdateBudgetInput) (*costfluent.Budget, error) {
	add, err := thresholds(in.AddAlertThresholds)
	if err != nil {
		return nil, err
	}
	input := &costfluent.UpdateBudgetInput{
		Name: optional(in.Name), Amount: optionalDecimal(in.Amount),
		CostReportID: optional(in.CostReportID), SegmentID: optional(in.SegmentID),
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
	Measure       string   `json:"measure,omitempty" jsonschema:"condition: cost or commitmentCoverage"`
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

// alertGrouping is the one grouping a condition alert's group_by names, parsed as a report's.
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

// UnitCostArgs are what a unitCostAbove alert divides its cost by, as a report's unit cost takes them.
type UnitCostArgs struct {
	UnitCostMetricID string   `json:"unit_cost_metric_id,omitempty" jsonschema:"unitCostAbove's business metric (bmt_...)"`
	UnitCostLabels   []string `json:"unit_cost_labels,omitempty" jsonschema:"pairs its metric values match, such as region=eu"`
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
	ThresholdType    string   `json:"threshold_type" jsonschema:"absolute (an amount), percentageIncrease (over comparison_period), budgetPercentage (month to date), tagCoverageBelow (tagged share), unitCostAbove (7-day cost per unit) or condition"`
	ThresholdValue   string   `json:"threshold_value" jsonschema:"a decimal: an amount or a percent"`
	ComparisonPeriod string   `json:"comparison_period,omitempty" jsonschema:"previousDay, previousWeek, previousMonth, sameDayLastMonth or previousQuarter"`
	MinimumAmount    string   `json:"minimum_amount,omitempty" jsonschema:"the smallest increase a percent change must reach, a decimal"`
	ProviderIDs      []string `json:"provider_ids,omitempty" jsonschema:"the connections (prv_...) watched; every one when omitted"`
	FilterArg
	AppIDs                     []string `json:"app_ids,omitempty" jsonschema:"the channels it notifies"`
	EvaluationFrequencyMinutes *int     `json:"evaluation_frequency_minutes,omitempty" jsonschema:"minutes between evaluations; 60 when omitted"`
	CostAlertConditionArgs
	GroupingArgs
	Severity string `json:"severity,omitempty" jsonschema:"info, warning or critical"`
	UnitCostArgs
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
		ProviderIDs: in.ProviderIDs, Filter: optional(in.Filter), AppIDs: in.AppIDs,
		EvaluationFrequencyMinutes: in.EvaluationFrequencyMinutes,
		Condition:                  in.condition(), GroupBy: grouping, Severity: optional(in.Severity),
		UnitCostMetricID: optional(in.UnitCostMetricID), UnitCostLabelFilter: labels, UnitCostScale: in.UnitCostScale,
	})
}

var errEmptyProviders = errors.New("provider_ids names at least one connection; omit it to keep the ones the alert watches")

type UpdateCostAlertInput struct {
	CostAlertID string `json:"cost_alert_id" jsonschema:"the cost alert to change"`
	WorkspaceArg
	Name             string   `json:"name,omitempty" jsonschema:"the alert's new name"`
	ThresholdType    string   `json:"threshold_type,omitempty" jsonschema:"absolute (an amount), percentageIncrease (over comparison_period), budgetPercentage (month to date), tagCoverageBelow (tagged share), unitCostAbove (7-day cost per unit) or condition"`
	ThresholdValue   string   `json:"threshold_value,omitempty" jsonschema:"a decimal: an amount or a percent"`
	ComparisonPeriod string   `json:"comparison_period,omitempty" jsonschema:"previousDay, previousWeek, previousMonth, sameDayLastMonth or previousQuarter"`
	MinimumAmount    string   `json:"minimum_amount,omitempty" jsonschema:"the smallest increase a percent change must reach, a decimal; 0 removes it"`
	ProviderIDs      []string `json:"provider_ids,omitempty" jsonschema:"the connections (prv_...) to watch instead, at least one"`
	FilterArg
	AddAppIDs                  []string `json:"add_app_ids,omitempty" jsonschema:"channels added beside its own"`
	EvaluationFrequencyMinutes *int     `json:"evaluation_frequency_minutes,omitempty" jsonschema:"minutes between evaluations"`
	CostAlertConditionArgs
	GroupingArgs
	ClearGroupBy bool   `json:"clear_group_by,omitempty" jsonschema:"removes the grouping"`
	Severity     string `json:"severity,omitempty" jsonschema:"info, warning or critical"`
	UnitCostArgs
}

func (h *handlers) updateCostAlert(ctx context.Context, in UpdateCostAlertInput) (*costfluent.CostAlert, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if in.ProviderIDs != nil && len(in.ProviderIDs) == 0 {
		return nil, errEmptyProviders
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
		Filter: optional(in.Filter), EvaluationFrequencyMinutes: in.EvaluationFrequencyMinutes,
		Condition: in.condition(), GroupBy: grouping, ClearGroupBy: in.ClearGroupBy,
		Severity:         optional(in.Severity),
		UnitCostMetricID: optional(in.UnitCostMetricID), UnitCostLabelFilter: labels, UnitCostScale: in.UnitCostScale,
	}
	if in.ProviderIDs != nil {
		input.ProviderIDs = &in.ProviderIDs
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

type CreateDashboardInput struct {
	WorkspaceArg
	Title string `json:"title" jsonschema:"the dashboard's title"`
	DateRange
	DateBin string `json:"date_bin,omitempty" jsonschema:"day, week, month, quarter or cumulative"`
}

func (h *handlers) createDashboard(ctx context.Context, in CreateDashboardInput) (*costfluent.Dashboard, error) {
	ws, err := h.workspace(in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return h.client.CreateDashboard(ctx, &costfluent.CreateDashboardInput{
		WorkspaceID: ws, Title: in.Title, DateInterval: optional(in.DateInterval), DateBin: optional(in.DateBin),
		StartDate: optional(in.StartDate), EndDate: optional(in.EndDate),
	})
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
	Type         string `json:"type,omitempty" jsonschema:"costReport (the default) for a saved report, or text"`
	CostReportID string `json:"cost_report_id,omitempty" jsonschema:"the saved report a costReport widget draws, as list_cost_reports names it"`
	Display      string `json:"display,omitempty" jsonschema:"how a costReport widget draws its report: chart, table or kpi"`
	Content      string `json:"content,omitempty" jsonschema:"a text widget's words, at most 10,000 characters"`
	Column       *int   `json:"column,omitempty" jsonschema:"the widget's first column, from 0 of the dashboard's 12"`
	Row          *int   `json:"row,omitempty" jsonschema:"the widget's first row, from 0"`
	Width        *int   `json:"width,omitempty" jsonschema:"the widget's width in columns, 1 to 12"`
	Height       *int   `json:"height,omitempty" jsonschema:"the widget's height in rows"`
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
		Type: in.Type, CostReportID: optional(in.CostReportID), Display: optional(in.Display),
		Content: optional(in.Content), Title: in.Title, Position: position,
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
