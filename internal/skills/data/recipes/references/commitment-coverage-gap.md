# Commitment coverage gap

## Outcome

Per provider and month, the eligible on-demand cost commitments did not cover, the coverage and utilization percentages, the unused commitment, and the services holding most of the uncovered usage.

## Tools

1. `get_commitment_coverage` with granularity month over the last three complete months.
2. `query_costs` over the same months grouped by `ServiceName`, filtered to `costs.pricing_category = 'Standard'` for the on-demand usage, to name where the gap sits.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing. Coverage is a figure to act on, not a purchase recommendation; the savings queue holds those.

Docs: https://docs.costfluent.com/optimization/commitments
