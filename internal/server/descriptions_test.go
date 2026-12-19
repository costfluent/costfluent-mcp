package server

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
)

// contractEnum is the values the contract's schema name takes, its enum and its extensible enum.
func contractEnum(t *testing.T, name string) []string {
	t.Helper()
	raw, err := os.ReadFile("../costfluent/testdata/public.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Components struct {
			Schemas map[string]struct {
				Enum       []string `json:"enum"`
				Extensible []string `json:"x-extensible-enum"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatal(err)
	}
	schema, ok := contract.Components.Schemas[name]
	if !ok {
		t.Fatalf("the contract has no schema %s", name)
	}
	return append(schema.Enum, schema.Extensible...)
}

// unfolded is every name a folded list of windows stands for: last{3,7}Days is last3Days and last7Days.
func unfolded(names []string) []string {
	var out []string
	for _, name := range names {
		before, rest, folded := strings.Cut(name, "{")
		if !folded {
			out = append(out, name)
			continue
		}
		numbers, after, _ := strings.Cut(rest, "}")
		for number := range strings.SplitSeq(numbers, ",") {
			out = append(out, before+number+after)
		}
	}
	return out
}

// The windows date_interval lists are the ones a cost report and a dashboard take: a name the
// contract adds is one no assistant asks for until the list has it, and a name it drops is one the
// API refuses.
func TestDateIntervalsAreTheContractsDateInterval(t *testing.T) {
	want := slices.Sorted(slices.Values(contractEnum(t, "DateInterval")))
	got := slices.Sorted(slices.Values(append(unfolded(dateIntervals), customInterval)))
	if !slices.Equal(got, want) {
		t.Errorf("dateIntervals and custom are %v, the contract's DateInterval %v", got, want)
	}
}

// Every tool that takes date_interval lists its windows itself, because a token may be served that
// tool and none other that does.
func TestEveryDateIntervalToolListsTheWindows(t *testing.T) {
	taking := 0
	for _, tool := range servedTools(t, costfluent.Capabilities(), true) {
		if _, ok := properties(t, tool)["date_interval"]; !ok {
			continue
		}
		taking++
		if !strings.Contains(tool.Description, dateIntervalNames) {
			t.Errorf("%s takes date_interval and does not list its windows: %q", tool.Name, tool.Description)
		}
	}
	if taking == 0 {
		t.Error("no tool takes date_interval")
	}
}

// An input whose description lists the values the API takes is all an assistant knows of them, so
// a value the contract adds and the description leaves out is one no assistant asks for. Each row is
// an input whose description lists every value, held to the contract schema of the parameter it
// sends. An input that names a sample of a long list, as a commitment's provider does, is not listed.
func TestInputDescriptionsListEveryValueTheContractTakes(t *testing.T) {
	raw, err := os.ReadFile("../costfluent/testdata/public.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Components struct {
			Schemas map[string]struct {
				Enum       []string `json:"enum"`
				Extensible []string `json:"x-extensible-enum"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		input  any
		field  string
		schema string
		// omitted maps a declared value the description leaves out on purpose to why.
		omitted map[string]string
	}{
		{ListSavingsItemsInput{}, "Tab", "SavingsQueueTab", nil},
		{ListSavingsItemsInput{}, "Source", "SavingsItemSource", nil},
		{ListSavingsItemsInput{}, "Kind", "SavingsItemKind", nil},
		{ListSavingsItemsInput{}, "Sort", "SavingsQueueSort", nil},
		{ListCommitmentsInput{}, "Status", "CommitmentExpiryStatus", nil},
		{KubernetesEfficiencyInput{}, "Level", "KubernetesEfficiencyLevel", nil},
		{ListBigQueryJobsInput{}, "Sort", "BigQueryJobSort", nil},
		{QueryCostsInput{}, "Granularity", "DateBin", nil},
		{QueryCostsInput{}, "Amount", "CostAmount", nil},
		{ReportFields{}, "Amount", "CostAmount", nil},
		{ReportFields{}, "ChartType", "ChartType", nil},
		{CostAlertConditionArgs{}, "Measure", "CostAlertMeasure", nil},
		{UnitCostArgs{}, "UnitCostMetricID", "CostAlertMeasure", map[string]string{
			"cost": "it is divided by no metric", "commitmentCoverage": "it is divided by no metric",
		}},
		{CreateAnnotationInput{}, "Category", "AnnotationCategory", nil},
		{UpdateAnnotationInput{}, "Category", "AnnotationCategory", nil},
		{DashboardContextArg{}, "Amount", "CostAmount", nil},
		{DashboardContextArg{}, "ComparisonMode", "ComparisonMode", nil},
		{WidgetOptionsArg{}, "Palette", "ChartPalette", nil},
		{WidgetOptionsArg{}, "RangeComparison", "ComparisonMode", nil},
		{WidgetOptionsArg{}, "RangeBin", "DateBin", nil},
		{WidgetOptionsArg{}, "TableView", "WidgetTableView", nil},
		{WidgetOptionsArg{}, "TableSort", "WidgetTableSort", nil},
		{WidgetOptionsArg{}, "TableDirection", "SortDirection", nil},
		{AddDashboardWidgetInput{}, "Type", "WidgetType", nil},
		{AddDashboardWidgetInput{}, "Display", "WidgetDisplay", nil},
		{QueryCostsInput{}, "Measure", "CostMeasure", nil},
	} {
		schema, ok := contract.Components.Schemas[c.schema]
		if !ok {
			t.Errorf("the contract has no schema %s", c.schema)
			continue
		}
		values := append(schema.Enum, schema.Extensible...)
		if len(values) == 0 {
			t.Errorf("the contract's %s lists no values", c.schema)
			continue
		}
		field, ok := reflect.TypeOf(c.input).FieldByName(c.field)
		if !ok {
			t.Errorf("%T has no field %s", c.input, c.field)
			continue
		}
		description := field.Tag.Get("jsonschema")
		for value, reason := range c.omitted {
			if !slices.Contains(values, value) {
				t.Errorf("the contract's %s no longer declares %q, which %T.%s leaves out because %s; remove the omission",
					c.schema, value, c.input, c.field, reason)
			}
			if regexp.MustCompile(`\b` + regexp.QuoteMeta(value) + `\b`).MatchString(description) {
				t.Errorf("%T.%s's description names %q, which it leaves out because %s; remove the omission", c.input, c.field, value, reason)
			}
		}
		for _, value := range values {
			if _, omitted := c.omitted[value]; omitted {
				continue
			}
			if !regexp.MustCompile(`\b` + regexp.QuoteMeta(value) + `\b`).MatchString(description) {
				t.Errorf("%T.%s's description leaves out %q, which %s takes: %q", c.input, c.field, value, c.schema, description)
			}
		}
	}
}

// The API refuses a direct segment without an owner, a product and a cost centre, yet the input
// schema marks none of them required, because a shared segment takes none. The description is all
// that tells an assistant, so it names each by the argument the tool takes.
func TestCreateSegmentDescriptionNamesWhatADirectSegmentNeeds(t *testing.T) {
	api, srv := newFakeAPI(t, map[string]token{tokenSecret: {capabilities: costfluent.Capabilities()}})
	api.setAgentWrites(true)
	res, err := session(t, srv.URL, tokenSecret).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(res.Tools, func(tool *mcp.Tool) bool { return tool.Name == "create_segment" })
	if i < 0 {
		t.Fatal("tools/list holds no create_segment")
	}
	tool := res.Tools[i]
	props := properties(t, tool)
	for _, arg := range []string{"team_id", "team_label", "product", "cost_centre"} {
		if _, ok := props[arg]; !ok {
			t.Errorf("create_segment takes no %s", arg)
		}
		if !regexp.MustCompile(`\b` + arg + `\b`).MatchString(tool.Description) {
			t.Errorf("create_segment's description does not name %s, which a direct segment needs: %q", arg, tool.Description)
		}
	}
}
