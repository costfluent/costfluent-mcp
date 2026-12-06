# Explain a report slice

## Outcome

For one group and period of a saved report (a service in a week, an account on a day), its figure, what lies inside it by resource and SKU, and the notes members pinned to those days.

## Tools

1. `get_cost_report_data` for the report, to read the slice's figure.
2. `query_costs` over the slice's dates with the report's filter narrowed to the group, grouped by `ResourceId` then `Sku`.
3. `list_annotations` for the report and the same dates.

The breakdown comes from `query_costs`, which leaves credits and refunds out, counts tax and reads effective cost. When the report's settings differ (they come with `list_cost_reports`), the breakdown does not add up to the slice by that much: say so rather than reading the gap as missing cost.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing; it offers `create_annotation` when the user wants the explanation pinned to the day, as its own confirmed write.

Docs: https://docs.costfluent.com/cost-reports/annotations
