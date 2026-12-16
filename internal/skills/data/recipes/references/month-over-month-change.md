# Month over month change

## Outcome

Last month against the month before, per provider and service: each one's cost in both months, the change in amount and percent, largest change first, and the total, in one currency.

## Tools

1. `query_costs` with date interval lastMonth, granularity month, grouped by `Provider` then `ServiceName`.
2. `query_costs` with the month before as a custom start and end date, the same grouping.
3. `get_cost_change` with the last month's `month` (YYYY-MM): the change split by service, its components and residual adding up to it, to say which services carry the change; it needs change investigation in the organization's plan, and without it the two reads above still answer.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing; for why a service moved, it hands over to `investigate-cost-change`.

Docs: https://docs.costfluent.com/cost-reports/explore
