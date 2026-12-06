# Weekly services report

## Outcome

Spend per service per week over the last 30 days, the week against the week before for each service, largest change first, and, after a yes, the same view saved as a weekly report the team can open again.

## Tools

1. `list_cost_reports` to see whether such a report exists.
2. `query_costs` with date interval last30Days, granularity week, grouped by `ServiceName`.
3. `create_cost_report` titled for the request, with the same window, a weekly date bin, the grouping, chart stackedBar, measure cost, amortized, credits and refunds left out and tax counted, as the figures shown were, after the yes.
4. `get_cost_report_data` for the saved report, to read it back.

## Confirm before

`create_cost_report`: show the figures, then the title, window, date bin, grouping, filter and chart it will save, and ask. Save nothing without a yes.

## Leaves behind

One saved cost report, or nothing when the user says no.

Docs: https://docs.costfluent.com/cost-reports/explore
