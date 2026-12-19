package costfluent

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// BigQueryJobList is the finished BigQuery query jobs of a workspace's Google Cloud projects over a
// window with what each cost, job by job or grouped by a label
type BigQueryJobList struct {
	// Currency is the presentation currency; nil when the window mixes currencies unconverted, and
	// then no cost is stated
	Currency *string          `json:"currency,omitempty"`
	Rows     []BigQueryJobRow `json:"rows"`
	// Truncated is true when more rows matched than the read returns (500); those that sort last
	// were left out
	Truncated bool `json:"truncated"`
	// Total is every job of the window, those left out of Rows included
	Total BigQueryJobTotal `json:"total"`
	// FailedOrStopped is the jobs that failed or were stopped, which cost what they had used by then
	FailedOrStopped BigQueryJobTotal `json:"failedOrStopped"`
	// UnmatchedCost is the billed query cost none of the jobs explains; nil when it is not known
	UnmatchedCost *Decimal `json:"unmatchedCost,omitempty"`
	// Unconverted is the query cost that had no rate into Currency
	Unconverted []CurrencyAmount `json:"unconverted"`
	// Projects is what the last read of each project's jobs answered; empty when none is read
	Projects []BigQueryJobProject `json:"projects"`
	// HistoryFloor is the earliest day the plan let the read reach, when it withheld older data
	HistoryFloor *string `json:"historyFloor,omitempty"`
}

// BigQueryJobTotal is a number of jobs and what they cost
type BigQueryJobTotal struct {
	Jobs int64 `json:"jobs"`
	// Cost is nil when it is not known
	Cost *Decimal `json:"cost,omitempty"`
	// JobsWithoutCost is the jobs the bill has no priced line for yet, which Cost leaves out
	JobsWithoutCost int64 `json:"jobsWithoutCost"`
}

// BigQueryJobRow is one job, or the jobs that share a value of the label grouped by
type BigQueryJobRow struct {
	// Job is nil on a label's row
	Job *BigQueryJobFacts `json:"job,omitempty"`
	// LabelValue is nil on a job's row and on the row of the jobs without the label
	LabelValue *string `json:"labelValue,omitempty"`
	Jobs       int64   `json:"jobs"`
	// Cost is the share of the day's billed query cost; nil when it is not known
	Cost            *Decimal `json:"cost,omitempty"`
	JobsWithoutCost int64    `json:"jobsWithoutCost"`
	SlotHours       float64  `json:"slotHours"`
	TebibytesBilled float64  `json:"tebibytesBilled"`
	// ComputeIntensity is slot-hours per tebibyte billed; nil when no byte was billed
	ComputeIntensity *float64 `json:"computeIntensity,omitempty"`
	DurationMs       float64  `json:"durationMs"`
}

// BigQueryJobFacts is what is kept of one job. Its statement is not.
type BigQueryJobFacts struct {
	Project       string    `json:"project"`
	Location      string    `json:"location"`
	JobID         string    `json:"jobId"`
	CreatedAt     time.Time `json:"createdAt"`
	StatementType string    `json:"statementType"`
	// OnReservation is true when the job ran on reserved slots rather than on demand
	OnReservation bool `json:"onReservation"`
	CacheHit      bool `json:"cacheHit"`
	// ErrorReason is Google's reason for a job that failed or was stopped; nil for one that succeeded
	ErrorReason *string           `json:"errorReason,omitempty"`
	Labels      map[string]string `json:"labels"`
}

// BigQueryJobProject is what the last read of one project's jobs in one location answered
type BigQueryJobProject struct {
	Project  string `json:"project"`
	Location string `json:"location"`
	// Outcome is collected when the jobs were read; any other value says why they were not
	Outcome     string    `json:"outcome"`
	Detail      *string   `json:"detail,omitempty"`
	CollectedAt time.Time `json:"collectedAt"`
}

// BigQueryJobDetails is one job with what it cost and what Google answered about it for this read
type BigQueryJobDetails struct {
	Currency *string         `json:"currency,omitempty"`
	Job      BigQueryJobRow  `json:"job"`
	Live     BigQueryLiveJob `json:"live"`
}

// BigQueryLiveJob is a job's statement, tables and stages, read from Google for one request and
// neither stored nor logged by Costfluent
type BigQueryLiveJob struct {
	// Outcome is read when Google answered, and off when the connection does not show statements;
	// every other field is empty unless it is read
	Outcome   string                   `json:"outcome"`
	Statement *string                  `json:"statement,omitempty"`
	Tables    []BigQueryTableReference `json:"tables"`
	// ReadsOtherTables is true when the job also read tables of projects the workspace does not read,
	// which are not named
	ReadsOtherTables bool                    `json:"readsOtherTables"`
	Stages           []BigQueryJobStageUsage `json:"stages"`
}

// BigQueryTableReference names a table a job read
type BigQueryTableReference struct {
	Project string `json:"project"`
	Dataset string `json:"dataset"`
	Table   string `json:"table"`
}

// BigQueryJobStageUsage is what one stage of a job's query plan used
type BigQueryJobStageUsage struct {
	Name           string `json:"name"`
	SlotMs         int64  `json:"slotMs"`
	RecordsRead    int64  `json:"recordsRead"`
	RecordsWritten int64  `json:"recordsWritten"`
	ShuffleBytes   int64  `json:"shuffleBytes"`
}

// ListBigQueryJobsOptions is the window, grouping and order of a job list. Dates are calendar days,
// YYYY-MM-DD, both included, at most 35 of them. LabelKey groups the jobs by that label's value; Sort
// is cost, the default, or intensity.
type ListBigQueryJobsOptions struct {
	StartDate string
	EndDate   string
	LabelKey  string
	Sort      string
}

// ListBigQueryJobs reads what the workspace's BigQuery query jobs cost over a window
func (c *Client) ListBigQueryJobs(ctx context.Context, workspaceID string, opts *ListBigQueryJobsOptions) (*BigQueryJobList, error) {
	req, err := c.newWorkspaceRequest(ctx, http.MethodGet, "/v1/bigquery/jobs", workspaceID, nil)
	if err != nil {
		return nil, err
	}

	if opts != nil {
		q := req.URL.Query()
		setIf(q, "startDate", opts.StartDate)
		setIf(q, "endDate", opts.EndDate)
		setIf(q, "labelKey", opts.LabelKey)
		setIf(q, "sort", opts.Sort)
		req.URL.RawQuery = q.Encode()
	}

	var jobs BigQueryJobList
	if err := c.do(req, &jobs); err != nil {
		return nil, err
	}
	return &jobs, nil
}

// GetBigQueryJob reads one job with what it cost and, where its connection shows statements, its
// statement, tables and stages. A job id is unique only within a project and location.
func (c *Client) GetBigQueryJob(ctx context.Context, workspaceID, project, location, jobID string) (*BigQueryJobDetails, error) {
	req, err := c.newWorkspaceRequest(ctx, http.MethodGet, "/v1/bigquery/jobs/"+url.PathEscape(jobID), workspaceID, nil)
	if err != nil {
		return nil, err
	}

	q := req.URL.Query()
	q.Set("project", project)
	q.Set("location", location)
	req.URL.RawQuery = q.Encode()

	var job BigQueryJobDetails
	if err := c.do(req, &job); err != nil {
		return nil, err
	}
	return &job, nil
}
