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
	WorkspaceID string `json:"workspace_id,omitempty" jsonschema:"the workspace; a workspace token's own when omitted"`
}

// Dates is an optional range of days.
type Dates struct {
	StartDate string `json:"start_date,omitempty" jsonschema:"the first day, YYYY-MM-DD"`
	EndDate   string `json:"end_date,omitempty" jsonschema:"the last day, inclusive, YYYY-MM-DD"`
}

// RequiredDates is a range of days a tool cannot read without.
type RequiredDates struct {
	StartDate string `json:"start_date" jsonschema:"the first day, YYYY-MM-DD"`
	EndDate   string `json:"end_date" jsonschema:"the last day, inclusive, YYYY-MM-DD"`
}

// DateRange is a window named by date_interval, or custom between its dates.
type DateRange struct {
	DateInterval string `json:"date_interval,omitempty" jsonschema:"the window by name, as the description lists"`
	Dates
}

// dateIntervals are the windows date_interval names, as the contract's DateInterval spells them,
// but custom, which takes dates. A tool that takes DateRange lists them in its description
// (dateIntervalNames), since a struct tag cannot be built from them.
var dateIntervals = []string{
	"thisMonth", "lastMonth", "last3Days", "last7Days", "last14Days", "last30Days", "last90Days",
	"last3Months", "last6Months", "last12Months", "last24Months", "last36Months",
	"last3CompleteMonths", "last6CompleteMonths", "last12CompleteMonths", "last24CompleteMonths", "last36CompleteMonths",
	"thisQuarter", "lastQuarter", "thisYear", "lastYear", "yearToDate",
	"throughMonthEnd", "throughNextMonth", "throughNext3Months", "throughNext6Months",
}

// customInterval is the date_interval whose window is start_date to end_date.
const customInterval = "custom"

// dateIntervalNames is the sentence a DateRange tool's description carries.
var dateIntervalNames = " date_interval is one of " + strings.Join(dateIntervals, ", ") + ", or " + customInterval + " with start_date and end_date."

// FilterArg is the cost filter a tool narrows its costs by.
type FilterArg struct {
	Filter string `json:"filter,omitempty" jsonschema:"a Costfluent cost filter (CQL), such as costs.provider = 'aws' AND costs.service = 'AmazonEC2'"`
}

// GroupingArgs are the slots a tool breaks costs down by.
type GroupingArgs struct {
	GroupBy []string `json:"group_by,omitempty" jsonschema:"up to three groupings, outermost first, such as ServiceName, Provider, Region, SubAccount, or Tag:<key> for a tag key"`
}

// PageArg is the page of a listing a tool reads.
type PageArg struct {
	Page int `json:"page,omitempty" jsonschema:"the page to read, from 1"`
}
