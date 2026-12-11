package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestSmokeWritesAgainstADeployedAPI calls every write tool once against a deployed Public API,
// on objects it names mcp-smoke-<run>, and deletes what it created through the SDK. It runs only
// with an organization token whose organization lets AI agents create and change objects and which
// carries every write capability, in an organization holding an anomaly, an open savings finding
// and a cost alert that has fired: the implementer mints that token for the run in a dev
// organization and revokes it after, so no stored secret can write. Acknowledging the anomaly,
// accepting the finding and marking the firing expected are not undone. The alert's test and the
// subscription's send go to an email channel at example.test, which receives nothing, and spend
// one of the organization's 10 sends an hour.
func TestSmokeWritesAgainstADeployedAPI(t *testing.T) {
	token := os.Getenv(smokeWriteTokenEnv)
	if token == "" {
		t.Skip(smokeWriteTokenEnv + " is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cs, stderr := smokeSession(ctx, t, token)

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	served := servedWrites(tools.Tools)
	if missing := slices.DeleteFunc(writeTools(), func(name string) bool { return slices.Contains(served, name) }); len(missing) > 0 {
		t.Fatalf("the token is not served the write tools %v: its organization must let AI agents create and change objects and it must carry every write capability\n%s", missing, stderr)
	}
	workspace := smokeWorkspace(ctx, t, cs, tools.Tools)
	name := fmt.Sprintf("mcp-smoke-%d", time.Now().UTC().Unix())
	inWorkspace := func(args map[string]any) map[string]any {
		if workspace != "" {
			args["workspace_id"] = workspace
		}
		return args
	}

	sdk := costfluent.NewClient(costfluent.WithAPIKey(token), costfluent.WithBaseURL(smokeBase()))
	var cleanups []func(context.Context) error
	t.Cleanup(func() {
		cleanupCtx, done := context.WithTimeout(context.Background(), time.Minute)
		defer done()
		for _, cleanup := range slices.Backward(cleanups) {
			if err := cleanup(cleanupCtx); err != nil {
				t.Errorf("deleting what the smoke created: %v", err)
			}
		}
	})
	called := map[string]bool{}
	call := func(tool string, args map[string]any) string {
		called[tool] = true
		return smokeCall(ctx, t, cs, tool, args)
	}

	report := smokeID(t, "create_cost_report", call("create_cost_report", inWorkspace(map[string]any{"title": name})))
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteCostReport(ctx, workspace, report) })
	call("update_cost_report", inWorkspace(map[string]any{"cost_report_id": report, "title": name + "-updated"}))

	annotation := smokeID(t, "create_annotation", call("create_annotation", inWorkspace(map[string]any{
		"date": time.Now().UTC().Format(time.DateOnly), "text": name, "cost_report_ids": []string{report},
	})))
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteAnnotation(ctx, workspace, annotation) })

	budget := smokeID(t, "create_budget", call("create_budget", inWorkspace(map[string]any{
		"name": name, "currency": "USD", "amount": "100", "cost_report_id": report,
	})))
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteBudget(ctx, budget) })
	call("update_budget", map[string]any{"budget_id": budget, "add_alert_thresholds": []string{"80"}})

	alert := smokeID(t, "create_cost_alert", call("create_cost_alert", inWorkspace(map[string]any{
		"name": name, "threshold_type": "absolute", "threshold_value": "100",
	})))
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteCostAlert(ctx, workspace, alert) })
	call("update_cost_alert", inWorkspace(map[string]any{"cost_alert_id": alert, "name": name + "-updated"}))
	call("pause_cost_alert", inWorkspace(map[string]any{"cost_alert_id": alert}))
	call("resume_cost_alert", inWorkspace(map[string]any{"cost_alert_id": alert}))

	dashboard := smokeID(t, "create_dashboard", call("create_dashboard", inWorkspace(map[string]any{"title": name})))
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteDashboard(ctx, workspace, dashboard) })
	call("add_dashboard_widget", inWorkspace(map[string]any{"dashboard_id": dashboard, "title": name, "cost_report_id": report}))

	anomaly := smokeFirst(t, call("list_anomalies", inWorkspace(map[string]any{})), func(status string) bool { return status != "" })
	call("acknowledge_anomaly", inWorkspace(map[string]any{"anomaly_id": anomaly}))

	finding := smokeFirst(t, call("list_savings_items", inWorkspace(map[string]any{})), func(status string) bool { return status == "open" })
	call("assign_savings_item_owner", inWorkspace(map[string]any{"savings_item_id": finding, "owner": name}))
	call("set_savings_item_status", inWorkspace(map[string]any{"savings_item_id": finding, "status": "accepted"}))

	call("update_annotation", inWorkspace(map[string]any{"annotation_id": annotation, "text": name + "-updated"}))
	call("resolve_annotation", inWorkspace(map[string]any{"annotation_id": annotation}))
	call("reopen_annotation", inWorkspace(map[string]any{"annotation_id": annotation}))

	call("update_dashboard", inWorkspace(map[string]any{"dashboard_id": dashboard, "title": name + "-updated"}))
	widget := smokeID(t, "add_dashboard_widget", call("add_dashboard_widget", inWorkspace(map[string]any{"dashboard_id": dashboard, "title": name + "-second",
		"cost_report_id": report})))
	call("update_dashboard_widget", inWorkspace(map[string]any{"dashboard_id": dashboard, "widget_id": widget, "title": name + "-widget"}))
	call("set_default_dashboard", inWorkspace(map[string]any{"dashboard_id": dashboard, "is_default": false}))
	call("set_dashboard_saved_filter", inWorkspace(map[string]any{"dashboard_id": dashboard}))
	team, err := sdk.CreateTeam(ctx, &costfluent.CreateTeamInput{Name: name})
	if err != nil {
		t.Fatalf("creating the team a default dashboard is set on: %v", err)
	}
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteTeam(ctx, team.ID) })
	if err := sdk.SetTeamWorkspaceAccess(ctx, team.ID, workspace, &costfluent.SetTeamWorkspaceAccessInput{AccessLevel: "canView"}); err != nil {
		t.Fatalf("giving the team the workspace: %v", err)
	}
	call("set_team_default_dashboard", inWorkspace(map[string]any{"team_id": team.ID, "dashboard_id": dashboard}))

	segment := smokeID(t, "create_segment", call("create_segment", inWorkspace(map[string]any{"team_label": name, "product": name})))
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteSegment(ctx, workspace, segment) })
	call("update_segment", inWorkspace(map[string]any{"segment_id": segment, "product": name + "-updated"}))
	rule := smokeID(t, "create_allocation_rule", call("create_allocation_rule", inWorkspace(map[string]any{"name": name,
		"filter": "costs.provider = 'aws'", "segment_id": segment})))
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteAllocationRule(ctx, workspace, rule) })
	call("update_allocation_rule", inWorkspace(map[string]any{"allocation_rule_id": rule, "name": name + "-updated"}))
	rules, err := sdk.ListAllocationRules(ctx, workspace)
	if err != nil {
		t.Fatalf("reading the rules to reorder: %v", err)
	}
	order := make([]string, 0, len(rules))
	for _, r := range rules {
		order = append(order, r.ID)
	}
	call("reorder_allocation_rules", inWorkspace(map[string]any{"rule_ids": order}))
	tag := smokeID(t, "create_virtual_tag", call("create_virtual_tag", inWorkspace(map[string]any{"key": name,
		"rules": []map[string]any{{"value": "aws", "filter": "costs.provider = 'aws'"}}})))
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteVirtualTag(ctx, workspace, tag) })
	call("update_virtual_tag", inWorkspace(map[string]any{"virtual_tag_id": tag, "default_value": "other"}))

	metric, err := sdk.CreateBusinessMetric(ctx, &costfluent.CreateBusinessMetricInput{WorkspaceID: workspace, Name: name, Unit: "order"})
	if err != nil {
		t.Fatalf("creating the metric the import fills: %v", err)
	}
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteBusinessMetric(ctx, workspace, metric.ID) })
	call("import_business_metric_values", inWorkspace(map[string]any{"business_metric_id": metric.ID,
		"values": []map[string]any{{"date": time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly), "amount": "42"}}}))

	channel, err := sdk.CreateApp(ctx, &costfluent.CreateAppInput{Key: "email", Name: name,
		Config: map[string]any{"recipients": "mcp-smoke@example.test"}})
	if err != nil {
		t.Fatalf("creating the channel the alert and the subscription send to: %v", err)
	}
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteApp(ctx, channel.ID) })
	call("update_cost_alert", inWorkspace(map[string]any{"cost_alert_id": alert, "add_app_ids": []string{channel.ID}}))
	call("send_cost_alert_test", inWorkspace(map[string]any{"cost_alert_id": alert}))
	call("archive_cost_alert", inWorkspace(map[string]any{"cost_alert_id": alert}))
	call("restore_cost_alert", inWorkspace(map[string]any{"cost_alert_id": alert}))
	copied := smokeID(t, "duplicate_cost_alert", call("duplicate_cost_alert", inWorkspace(map[string]any{"cost_alert_id": alert})))
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteCostAlert(ctx, workspace, copied) })
	fired, event := smokeFiring(ctx, t, cs, inWorkspace)
	// A firing an earlier run marked expected is refused with 409, so a rerun passes on it.
	called["mark_cost_alert_event_expected"] = true
	smokeConflictAllowed(ctx, t, cs, "mark_cost_alert_event_expected", inWorkspace(map[string]any{"cost_alert_id": fired,
		"event_id": event, "note": name}))

	subscription := smokeID(t, "create_cost_report_subscription", call("create_cost_report_subscription", inWorkspace(map[string]any{
		"cost_report_id": report, "name": name, "schedule_type": "onDemand", "app_ids": []string{channel.ID}})))
	cleanups = append(cleanups, func(ctx context.Context) error { return sdk.DeleteCostReportSubscription(ctx, workspace, subscription) })
	call("update_cost_report_subscription", inWorkspace(map[string]any{"subscription_id": subscription,
		"blocks": []map[string]any{{"kind": "summary"}, {"kind": "topGroups", "limit": 5}}}))
	call("deactivate_cost_report_subscription", inWorkspace(map[string]any{"subscription_id": subscription}))
	call("activate_cost_report_subscription", inWorkspace(map[string]any{"subscription_id": subscription}))
	call("send_cost_report_subscription_now", inWorkspace(map[string]any{"subscription_id": subscription}))
	// The send is queued for the worker, so no run exists yet: a resend of one the API never made is
	// refused with 404, the API's answer passed on.
	called["resend_cost_report_subscription_run"] = true
	if text, refused := smokeTry(ctx, t, cs, "resend_cost_report_subscription_run", inWorkspace(map[string]any{
		"subscription_id": subscription, "run_id": "no-such-run"})); !refused || !strings.Contains(text, "404") {
		t.Errorf("resend_cost_report_subscription_run of an unknown run: %.300s, want the API's 404", text)
	}

	if uncalled := slices.DeleteFunc(writeTools(), func(tool string) bool { return called[tool] }); len(uncalled) > 0 {
		t.Errorf("the smoke never called the write tools %v; give each a call here", uncalled)
	}
	if strings.Contains(stderr.String(), token) {
		t.Error("the server logged its token")
	}
}

// smokeID reads the id of the object a create tool answers with.
func smokeID(t *testing.T, tool, text string) string {
	t.Helper()
	var created struct {
		ID string `json:"id"`
	}
	if json.Unmarshal([]byte(text), &created) != nil || created.ID == "" {
		t.Fatalf("%s answered no id: %s", tool, text)
	}
	return created.ID
}

// smokeFiring finds a cost alert that has fired and its latest firing, failing when none has.
func smokeFiring(ctx context.Context, t *testing.T, cs *mcp.ClientSession, inWorkspace func(map[string]any) map[string]any) (alert, event string) {
	t.Helper()
	var alerts struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(smokeCall(ctx, t, cs, "list_cost_alerts", inWorkspace(map[string]any{}))), &alerts); err != nil {
		t.Fatalf("reading the cost alerts: %v", err)
	}
	for _, a := range alerts.Items {
		var events struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		text := smokeCall(ctx, t, cs, "list_cost_alert_events", inWorkspace(map[string]any{"cost_alert_id": a.ID}))
		if json.Unmarshal([]byte(text), &events) == nil && len(events.Items) > 0 {
			return a.ID, events.Items[0].ID
		}
	}
	t.Fatal("no cost alert of the workspace has fired; smoke in an organization with a firing")
	return "", ""
}

// smokeTry calls a tool and returns its text and whether it was refused, failing only when the
// call itself fails.
func smokeTry(ctx context.Context, t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return text.String(), res.IsError
}

// smokeConflictAllowed calls a tool whose change an earlier run may have made, passing on the API's
// 409 as well as on success.
func smokeConflictAllowed(ctx context.Context, t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) {
	t.Helper()
	if text, refused := smokeTry(ctx, t, cs, name, args); refused && !strings.Contains(text, "409") {
		t.Errorf("%s refused: %s", name, text)
	}
}

// smokeFirst reads the id of the first listed item whose status matches, failing when none does.
func smokeFirst(t *testing.T, text string, matches func(status string) bool) string {
	t.Helper()
	var listed struct {
		Items []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(text), &listed); err != nil {
		t.Fatalf("reading the list: %v: %s", err, text)
	}
	for _, item := range listed.Items {
		if matches(item.Status) {
			return item.ID
		}
	}
	t.Fatalf("the list holds no item to act on; smoke in an organization with an anomaly and an open savings finding: %s", text)
	return ""
}
