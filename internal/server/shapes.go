package server

import "strings"

// The shapes below are the arguments many tools take, each worded once. A tool's input embeds the
// shape for any field it holds, and jsonschema-go flattens an embedded struct's fields into the
// tool's input schema as encoding/json reads them, so the argument names do not change. Every tool
// still carries its own copy of the wording in tools/list, which an assistant loads into every
// conversation: a shared wording is shorter than the tailored ones it replaced, and a tool that needs
// to say more says it in its description. TestRepeatedFieldsShareOneWording holds every tool to one
// wording per argument.
//
// Whether an argument is required is the omitempty of its JSON tag, which a struct tag cannot take
// from elsewhere, so Dates and RequiredDates spell the same wording twice; the test holds them equal.

// WorkspaceArg is the workspace a workspace-scoped tool reads or changes.
type WorkspaceArg struct {
	WorkspaceID string `json:"workspace_id,omitempty" jsonschema:"a workspace token's own when omitted"`
}

// Dates is an optional range of days.
type Dates struct {
	StartDate string `json:"start_date,omitempty" jsonschema:"first day, YYYY-MM-DD"`
	EndDate   string `json:"end_date,omitempty" jsonschema:"last day, inclusive, YYYY-MM-DD"`
}

// RequiredDates is a range of days a tool cannot read without.
type RequiredDates struct {
	StartDate string `json:"start_date" jsonschema:"first day, YYYY-MM-DD"`
	EndDate   string `json:"end_date" jsonschema:"last day, inclusive, YYYY-MM-DD"`
}

// DateRange is a window named by date_interval, or custom between its dates.
type DateRange struct {
	DateInterval string `json:"date_interval,omitempty" jsonschema:"a window the description lists"`
	Dates
}

// dateIntervals are the windows date_interval names, as the contract's DateInterval spells them,
// but custom, which takes dates. Windows that differ only by their number are folded into one name
// with the numbers in braces, because seven tools each carry the list.
var dateIntervals = []string{
	"thisMonth", "lastMonth", "last{3,7,14,30,90}Days", "last{3,6,12,24,36}Months", "last{3,6,12,24,36}CompleteMonths",
	"thisQuarter", "lastQuarter", "thisYear", "lastYear", "yearToDate",
	"throughMonthEnd", "throughNextMonth", "throughNext{3,6}Months",
}

// customInterval is the date_interval whose window is start_date to end_date.
const customInterval = "custom"

// dateIntervalNames is the sentence a DateRange tool's description carries, since a struct tag cannot
// be built from the list. It writes one folded name out, so none is sent with its braces. Every such
// tool holds the whole list: a token may be served create_dashboard and no cost read, so a pointer to
// another tool's list would lead nowhere.
var dateIntervalNames = " date_interval: " + strings.Join(dateIntervals, ", ") + " (as last30Days), or " + customInterval + " with start_date and end_date."

// FilterArg is the cost filter a tool narrows its costs by.
type FilterArg struct {
	Filter string `json:"filter,omitempty" jsonschema:"a cost filter (CQL), such as costs.provider = 'aws' AND costs.service = 'AmazonEC2'"`
}

// SavedFilterArg is the saved filter a report or an alert is read through on top of its own filter.
type SavedFilterArg struct {
	SavedFilterID string `json:"saved_filter_id,omitempty" jsonschema:"from list_saved_filters, on top of filter"`
}

// GroupingArgs are the slots a tool breaks costs down by.
type GroupingArgs struct {
	GroupBy []string `json:"group_by,omitempty" jsonschema:"up to four, outermost first, such as ServiceName, Provider, Region, SubAccount or Tag:<key>"`
}

// PageArg is the page of a listing a tool reads.
type PageArg struct {
	Page int `json:"page,omitempty" jsonschema:"from 1"`
}
