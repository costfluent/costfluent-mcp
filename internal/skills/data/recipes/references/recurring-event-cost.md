# Cost of a recurring event

## Outcome

The cost of each occurrence of a recurring job (a nightly batch, a scale-up) and the job as one number with its spread: each window's start and cost, then the count, mean, lowest, highest and sample standard deviation (the last only from two windows), every figure in the currency the answer names, so the reader can redo the mean. The figure is the cost of the scope the filter selects in each window, not the job's alone unless the filter isolates it.

## Tools

1. The occurrences, each with its time: `list_change_events` over the span the user names, keeping the deployments and merged pull requests (kind deployment or pullRequestMerged) of the repository or environment they name, each at its occurredAt; or `list_annotations` over the span with `text` holding the phrase they give ("nightly batch") or `tags` naming the job's tag, each note at its occurredAt; or the times the user gives.
2. `query_costs` once over the whole span at `granularity` hour with the job's `filter`; sum each window from its hourly rows rather than one call per window. Hours are UTC, go back at most 62 days, and one read covers at most 31 days: split a longer span into reads of at most 31 days.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing; it offers `build-cost-report` for a report over the span with the filter.

Ask for the job's filter first. A window is the occurrence's time and the hours after it the user names (two hours when they name none), because the cost an event causes follows it. The meta's connectionsWithoutHours names the connections whose cost has no hours: say their cost is missing from every hour window, not zero, and answer their share by day. Overlapping windows are refused with a request for shorter ones, and a window running past the meta's settledThrough is left out and named, because its cost is still arriving.

Day windows instead, from one `query_costs` call at `granularity` day: for a span reaching back past 62 days, and for a note with a date but no occurredAt. A day window is the note's date (a day in the workspace's time zone) and the days after it the user names (the day and the next when they name none); say the figures are by day.

Docs: https://docs.costfluent.com/cost-reports/annotations
