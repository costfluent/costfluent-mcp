package costfluent

import (
	"context"
	"testing"
)

func TestListBigQueryJobs(t *testing.T) {
	c, got := testClient(t, stub{200, `{"currency":"EUR","rows":[
		{"job":{"project":"shop","location":"EU","jobId":"orders","createdAt":"2026-03-04T12:00:00Z","statementType":"SELECT",
		"onReservation":false,"cacheHit":false,"errorReason":null,"labels":{"node_id":"model_orders"}},
		"labelValue":null,"jobs":1,"cost":"60.00000000","jobsWithoutCost":0,"slotHours":3,"tebibytesBilled":6,
		"computeIntensity":0.5,"durationMs":4200},
		{"job":null,"labelValue":"model_users","jobs":2,"cost":null,"jobsWithoutCost":2,"slotHours":1,"tebibytesBilled":0,
		"computeIntensity":null,"durationMs":10}],
		"truncated":true,"total":{"jobs":3,"cost":"100.00000000","jobsWithoutCost":2},
		"failedOrStopped":{"jobs":1,"cost":"10.00000000","jobsWithoutCost":0},"unmatchedCost":"7.00000000","unconverted":[],
		"projects":[{"project":"shop","location":"EU","outcome":"collected","detail":null,"collectedAt":"2026-03-05T03:00:00Z"}],
		"historyFloor":null}`})

	jobs, err := c.ListBigQueryJobs(context.Background(), "ws_1", &ListBigQueryJobsOptions{
		StartDate: "2026-03-01", EndDate: "2026-03-31", LabelKey: "node_id", Sort: "intensity",
	})
	if err != nil {
		t.Fatal(err)
	}
	g := (*got)[0]
	wantRequest(t, g, "GET", "/v1/bigquery/jobs")
	wantQuery(t, g, "workspaceId", "ws_1")
	wantQuery(t, g, "startDate", "2026-03-01")
	wantQuery(t, g, "endDate", "2026-03-31")
	wantQuery(t, g, "labelKey", "node_id")
	wantQuery(t, g, "sort", "intensity")
	if !jobs.Truncated || len(jobs.Rows) != 2 || jobs.Total.Jobs != 3 || jobs.FailedOrStopped.Jobs != 1 ||
		jobs.UnmatchedCost == nil || *jobs.UnmatchedCost != "7.00000000" ||
		len(jobs.Projects) != 1 || jobs.Projects[0].Outcome != "collected" {
		t.Fatalf("decoded %+v", jobs)
	}
	orders, users := jobs.Rows[0], jobs.Rows[1]
	if orders.Job == nil || orders.Job.JobID != "orders" || orders.Job.Labels["node_id"] != "model_orders" || orders.Job.ErrorReason != nil ||
		orders.Cost == nil || *orders.Cost != "60.00000000" || orders.ComputeIntensity == nil || *orders.ComputeIntensity != 0.5 {
		t.Fatalf("decoded %+v", orders)
	}
	// A cost that is not known is not a cost of zero.
	if users.Job != nil || users.LabelValue == nil || *users.LabelValue != "model_users" || users.Cost != nil || users.ComputeIntensity != nil {
		t.Fatalf("decoded %+v", users)
	}
}

func TestListBigQueryJobsLeavesOutWhatIsNotAsked(t *testing.T) {
	c, got := testClient(t, stub{200, `{"currency":null,"rows":[],"truncated":false,"total":{"jobs":0,"cost":null,"jobsWithoutCost":0},
		"failedOrStopped":{"jobs":0,"cost":null,"jobsWithoutCost":0},"unmatchedCost":null,"unconverted":[],"projects":[]}`})

	if _, err := c.ListBigQueryJobs(context.Background(), "", &ListBigQueryJobsOptions{StartDate: "2026-03-01", EndDate: "2026-03-31"}); err != nil {
		t.Fatal(err)
	}
	g := (*got)[0]
	wantQuery(t, g, "workspaceId", "ws_default")
	for _, key := range []string{"labelKey", "sort"} {
		if v, sent := g.Query[key]; sent {
			t.Errorf("query %s = %v, want it left out", key, v)
		}
	}
}

func TestGetBigQueryJob(t *testing.T) {
	c, got := testClient(t, stub{200, `{"currency":"EUR","job":{"job":{"project":"shop","location":"EU","jobId":"orders",
		"createdAt":"2026-03-04T12:00:00Z","statementType":"SELECT","onReservation":false,"cacheHit":false,"labels":{}},
		"jobs":1,"cost":"60.00000000","jobsWithoutCost":0,"slotHours":3,"tebibytesBilled":6,"durationMs":4200},
		"live":{"outcome":"read","statement":"SELECT 1","tables":[{"project":"shop","dataset":"sales","table":"orders"}],
		"readsOtherTables":true,"stages":[{"name":"S00: Input","slotMs":5,"recordsRead":7,"recordsWritten":1,"shuffleBytes":9}]}}`})

	job, err := c.GetBigQueryJob(context.Background(), "ws_1", "shop", "EU", "orders")
	if err != nil {
		t.Fatal(err)
	}
	g := (*got)[0]
	wantRequest(t, g, "GET", "/v1/bigquery/jobs/orders")
	wantQuery(t, g, "workspaceId", "ws_1")
	wantQuery(t, g, "project", "shop")
	wantQuery(t, g, "location", "EU")
	if job.Job.Job == nil || job.Job.Job.JobID != "orders" || job.Live.Outcome != "read" ||
		job.Live.Statement == nil || *job.Live.Statement != "SELECT 1" || !job.Live.ReadsOtherTables ||
		len(job.Live.Tables) != 1 || job.Live.Tables[0].Dataset != "sales" ||
		len(job.Live.Stages) != 1 || job.Live.Stages[0].RecordsRead != 7 || job.Live.Stages[0].ShuffleBytes != 9 {
		t.Fatalf("decoded %+v", job)
	}
}

func TestGetBigQueryJobWhoseStatementIsNotShown(t *testing.T) {
	c, _ := testClient(t, stub{200, `{"currency":"EUR","job":{"jobs":1,"jobsWithoutCost":0,"slotHours":3,"tebibytesBilled":6,"durationMs":1},
		"live":{"outcome":"off","statement":null,"tables":[],"readsOtherTables":false,"stages":[]}}`})

	job, err := c.GetBigQueryJob(context.Background(), "ws_1", "shop", "EU", "orders")
	if err != nil {
		t.Fatal(err)
	}
	if job.Live.Outcome != "off" || job.Live.Statement != nil {
		t.Fatalf("decoded %+v", job.Live)
	}
}
