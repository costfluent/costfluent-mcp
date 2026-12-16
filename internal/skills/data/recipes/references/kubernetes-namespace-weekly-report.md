# Kubernetes namespace weekly report

## Outcome

Kubernetes cost per namespace per week over the last 30 days, largest first, saved after a yes as a weekly report and, when the user asks, sent every week to a channel.

## Tools

1. `list_cost_reports` to see whether such a report exists.
2. `preview_cost_report` with date interval last30Days, a weekly date bin, grouped by `Cluster` then `Namespace`, chart stackedBar, measure cost, amortized, credits and refunds left out and tax counted, for the figures and the console link.
3. `create_cost_report` with exactly the previewed arguments and a title for the request, after the yes.
4. When the user wants it delivered: `list_delivery_channels`, `preview_cost_report_subscription` with schedule type weekly, then `create_cost_report_subscription` for the saved report, after its own yes; `weekly-report-to-a-channel` says what each needs.

## Confirm before

`create_cost_report`: show the figures, then the title, window, date bin, grouping and chart it will save, and ask. `create_cost_report_subscription`: show the message, the weekday, hour, time zone and channels, and ask again. Save nothing without a yes.

## Leaves behind

One saved cost report and, when asked, its weekly report subscription; nothing when the user says no.

The __idle__ namespace is capacity no pod requested, unless the workspace spreads idle capacity onto the namespaces that ran there. Requests change in the cluster's manifests, never through Costfluent.

Docs: https://docs.costfluent.com/optimization/kubernetes-efficiency
