# Budget against actual dashboard

## Outcome

A dashboard with one widget per budgeted report, each report's chart showing its budget's line, and a KPI of each, so spend against budget reads on one page.

## Tools

1. `list_budgets` for the budgets, their states and amounts.
2. `list_cost_reports` for the saved reports the budgets measure: a report with a cost budget shows it under its totals and as a line in its chart.
3. `create_dashboard` with a title and the current month, after the yes.
4. `add_dashboard_widget` for each report, display chart, and once more as display kpi, after the same yes.

## Confirm before

`create_dashboard` and `add_dashboard_widget`: show the dashboard's title and window and every widget with its report and display, and ask once for all of them.

## Leaves behind

One dashboard and its widgets in Costfluent. A budget measuring the whole workspace has no report to draw; it is named and left out.

Docs: https://docs.costfluent.com/planning/budgets
