# New spend anomalies

## Outcome

The services that began costing money in the window, from the anomalies of type new_spend: the service, day, new amount, region and contributors, newest first, and whether each is acknowledged.

## Tools

1. `list_anomalies` over the last 14 days, keeping the anomalies whose anomalyType is new_spend.
2. `list_annotations` over the same days, for the notes members left on them.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing. Acknowledging an anomaly is `acknowledge_anomaly`, a separate confirmed write this card does not make.

Docs: https://docs.costfluent.com/optimization/insights
