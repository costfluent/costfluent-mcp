# Cost of a recurring event

## Outcome

The cost of each occurrence of a recurring job (a nightly batch, a scale-up) and the job as one number with its spread: each window's date and cost, then the count, mean, lowest, highest and sample standard deviation (the last only from two windows), every figure in the currency the answer names, so the reader can redo the mean. The figure is the cost of the scope the filter selects in each window, not the job's alone unless the filter isolates it.

## Tools

1. `list_annotations` over the span the user names, keeping the notes whose text holds the phrase they give ("nightly batch", "scale-up").
2. `query_costs` once over the whole span at granularity day with the job's filter; sum each window from its daily rows rather than one call per window.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing; it offers `build-cost-report` for a report over the span with the filter.

Ask for the job's filter first. A window is the note's date and the days after it the user names (the day and the next when they name none). Overlapping windows are refused with a request for a shorter one, and a window running past the meta's settledThrough is left out and named, because its cost is still arriving. Day windows only: an annotation carries a date, not a time.

Docs: https://docs.costfluent.com/cost-reports/annotations
