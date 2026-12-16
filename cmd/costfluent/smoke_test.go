package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/costfluent/costfluent-mcp/internal/costfluent"
	"github.com/costfluent/costfluent-mcp/internal/server"
)

// The smoke test reads the stdio server's smoke variables, so one Read only token smokes both, and
// runs only when it is given one, so `go test ./...` never reaches a deployed API.
const (
	smokeTokenEnv   = "COSTFLUENT_MCP_SMOKE_API_TOKEN"
	smokeBaseURLEnv = "COSTFLUENT_MCP_SMOKE_BASE_URL"
	smokeBaseURL    = "https://api.costfluent.dev"
	// smokeDocsEnv set to skip leaves the docs commands out, as stack CI does.
	smokeDocsEnv = "COSTFLUENT_MCP_SMOKE_DOCS"
	// smokeCommandTimeout bounds one command, so a hung one fails under its own name. Only a command
	// is bounded: the smoke runs every read command as its own race-built process, about five
	// seconds each on a loaded gate machine, so a budget for the whole run shrinks with every command
	// the catalog gains until it kills a healthy run part way; go test's -timeout bounds the run.
	smokeCommandTimeout = 3 * time.Minute
)

// TestCLISmokeAgainstADeployedAPI runs the CLI smoke against a deployed Public API.
func TestCLISmokeAgainstADeployedAPI(t *testing.T) {
	token := os.Getenv(smokeTokenEnv)
	if token == "" {
		t.Skip(smokeTokenEnv + " is not set")
	}
	baseURL := os.Getenv(smokeBaseURLEnv)
	if baseURL == "" {
		baseURL = smokeBaseURL
	}
	smokeCLI(t, token, baseURL, os.Getenv(smokeDocsEnv) != "skip")
}

// TestCLISmokeAgainstTheFakeAPI runs the CLI smoke with a Read only token against the fake API, so a
// command the smoke cannot call with that token fails here, not first against a deployed API.
func TestCLISmokeAgainstTheFakeAPI(t *testing.T) {
	// Each run starts the CLI as a process per command, so the two run side by side and beside the
	// package's other long tests, which keeps the race run inside its timeout.
	t.Parallel()
	for name, agentWrites := range map[string]bool{"agent writes off": false, "agent writes on": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var reads []costfluent.Capability
			for _, e := range server.Catalog() {
				if !e.Writes && !slices.Contains(reads, e.Capability) {
					reads = append(reads, e.Capability)
				}
			}
			_, srv := newFakeAPI(t, map[string]token{tokenSecret: {name: "read-only", capabilities: reads, agentWrites: agentWrites}})
			smokeCLI(t, tokenSecret, srv.URL, false)
		})
	}
}

// smokeCLI runs the CLI as a process against the Public API at baseURL: whoami, then every read
// command once, each of which must exit 0 with JSON on stdout. The token is a Read only token, so
// the write commands are left out. It fails when list-cost-reports names no report, which would
// leave get-cost-report-data uncalled.
func smokeCLI(t *testing.T, token, baseURL string, docs bool) {
	t.Helper()
	env := append(withoutCostfluent(os.Environ()), mainEnv+"=1", "COSTFLUENT_API_TOKEN="+token, "COSTFLUENT_BASE_URL="+baseURL)

	cliRun := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), smokeCommandTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], args...)
		cmd.Env = env
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("costfluent %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
		}
		if strings.Contains(stdout.String()+stderr.String(), token) {
			t.Fatalf("costfluent %s printed the token", strings.Join(args, " "))
		}
		if !json.Valid(stdout.Bytes()) {
			t.Fatalf("costfluent %s printed no JSON:\n%s", strings.Join(args, " "), stdout.String())
		}
		t.Logf("costfluent %s: ok", args[0])
		return stdout.String()
	}

	var me struct {
		WorkspaceID *string `json:"workspaceId"`
	}
	if err := json.Unmarshal([]byte(cliRun("whoami")), &me); err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(cliRun("list-workspaces")), &listed); err != nil || len(listed.Items) == 0 {
		t.Fatalf("list-workspaces named no workspace: %v", err)
	}
	workspace := listed.Items[0].ID
	if me.WorkspaceID != nil {
		workspace = *me.WorkspaceID
	}

	commands, err := loadCommands()
	if err != nil {
		t.Fatal(err)
	}
	end := time.Now().UTC()
	window := []string{"--start-date", end.AddDate(0, 0, -7).Format(time.DateOnly), "--end-date", end.Format(time.DateOnly)}
	reportID, budgetID := "", ""
	for _, cmd := range commands {
		if cmd.writes {
			continue // a Read only token is refused every write; the server's write smoke makes them
		}
		args := []string{cmd.name}
		switch cmd.name {
		case "list-workspaces", "get-cost-report-data", "get-cost-report-sql", "get-cost-report-snapshots", "search-docs", "get-doc-page",
			"get-budget-grid":
			continue // called above, and below with a report list-cost-reports or a budget list-budgets names, and with the docs
		case "query-costs", "get-commitment-coverage", "list-change-events":
			args = append(args, window...)
		case "get-kubernetes-efficiency":
			args = append(append(args, window...), "--level", "cluster")
		case "get-skill":
			args = append(args, "--skill", "recipes", "--file", "references/weekly-services-pulse.md")
		case "search-saved-objects":
			args = append(args, "--query", "cost")
		case "get-cost-summary":
			args = append(args, "--date-interval", "last7Days")
		case "get-collection-status", "get-plan-usage":
			if me.WorkspaceID != nil {
				continue // an organization token's read, which the API refuses a workspace token
			}
		case "preview-cost-alert":
			args = append(args, "--threshold-type", "absolute", "--threshold-value", "100", "--days", "7")
		case "translate-cost-filter":
			args = append(args, "--cost-filter", "costs.provider = 'aws'")
		case "get-allocation-coverage":
			args = append(args, window...)
		case "trace-cost-line":
			args = append(args, "--service-name", "Amazon EC2")
		case "list-business-metric-values", "list-cost-alert-events", "get-dashboard-widget-data", "preview-allocation-rule",
			"list-cost-report-subscription-runs", "preview-cost-report-subscription":
			continue // a workspace need not hold a business metric, a cost alert, a report widget, a segment, a subscription or a channel to preview for; run_test.go calls them
		case "preview-virtual-tag", "list-delivery-channels", "list-teams":
			// The CLI offers every command, and these read behind manageTags and viewMembers, which a
			// Read only token lacks; run_test.go calls them.
			continue
		case "list-tag-keys":
			if me.WorkspaceID != nil {
				continue // an organization token's read, which the API refuses a workspace token
			}
		case "get-cost-change", "suggest-group-by":
			args = append(args, "--month", end.AddDate(0, -1, 0).Format("2006-01"))
		case "list-dimension-values":
			args = append(append(args, window...), "--dimension", "ServiceName")
		case "preview-cost-report":
			args = append(args, "--date-interval", "last7Days")
		case "get-cost-change-tree":
			args = append(append(args, window...), "--group-by", "ServiceName")
		}
		if takesFlag(cmd, "workspace-id") {
			args = append(args, "--workspace-id", workspace)
		}
		out := cliRun(args...)
		if cmd.name == "list-cost-reports" {
			var reports struct {
				Reports []struct {
					ID string `json:"id"`
				} `json:"reports"`
			}
			if json.Unmarshal([]byte(out), &reports) == nil && len(reports.Reports) > 0 {
				reportID = reports.Reports[0].ID
			}
		}
		if cmd.name == "list-budgets" {
			var budgets struct {
				Items []struct {
					ID      string `json:"id"`
					Measure string `json:"measure"`
				} `json:"items"`
			}
			if json.Unmarshal([]byte(out), &budgets) == nil {
				for _, b := range budgets.Items {
					if b.Measure == "cost" && budgetID == "" {
						budgetID = b.ID
					}
				}
			}
		}
	}
	// A workspace may hold no cost budget, which has a grid; get-budget-grid then waits for one.
	if budgetID != "" {
		cliRun("get-budget-grid", "--budget-id", budgetID, "--periods", "2", "--workspace-id", workspace)
	}
	if reportID == "" {
		t.Fatal("list-cost-reports named no report, so get-cost-report-data was never called; smoke with a token whose first workspace holds a saved report")
	}
	cliRun("get-cost-report-data", "--cost-report-id", reportID, "--workspace-id", workspace)
	cliRun("get-cost-report-snapshots", "--cost-report-id", reportID, "--workspace-id", workspace)
	cliRun("get-cost-report-sql", "--cost-report-id", reportID, "--dialect", "duckdb", "--workspace-id", workspace)

	// The docs commands need no token, and reach the docs portal rather than the API under test.
	if !docs {
		return
	}
	var found struct {
		Results []struct {
			URL string `json:"url"`
		} `json:"results"`
	}
	if out := cliRun("search-docs", "--query", "how do I manage budgets with Terraform?"); json.Unmarshal([]byte(out), &found) != nil || len(found.Results) == 0 {
		t.Fatalf("search-docs found nothing: %s", out)
	}
	if out := cliRun("get-doc-page", "--url", found.Results[0].URL); !strings.Contains(out, `"markdown"`) {
		t.Fatalf("get-doc-page read nothing at %s: %.200s", found.Results[0].URL, out)
	}
}

func takesFlag(cmd *command, flag string) bool {
	for _, p := range cmd.params {
		if p.flag == flag {
			return true
		}
	}
	return false
}
