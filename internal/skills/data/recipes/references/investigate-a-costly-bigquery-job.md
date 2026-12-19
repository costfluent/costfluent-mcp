# Investigate a costly BigQuery job

## Outcome

The BigQuery jobs that cost most over the window, what failed or stopped jobs cost, the query cost no job explains, and for the costliest job what it read and which stage used the slots.

## Tools

1. `list_bigquery_jobs` over the last 30 days, at most 35, for the costliest jobs first.
2. `list_bigquery_jobs` again with label_key when the jobs carry one, such as dbt's node_id, for the model behind many small jobs.
3. `list_bigquery_jobs` with sort intensity, for the jobs that use many slot-hours per TiB billed.
4. `get_bigquery_job` with the project, location and jobId of the costliest row. Its SQL, tables and stages are there only when live.outcome is read; off means its connection does not show statements.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing. The query changes in its own code, never through Costfluent.

Docs: https://docs.costfluent.com/optimization/bigquery-jobs
