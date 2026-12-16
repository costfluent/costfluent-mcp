# Spike alert with replay

## Outcome

A cost alert that tells a channel when a scope's daily cost spikes, its threshold sized from the last 45 days and replayed over them first: the days it would have fired and notified, with the actual and compared cost, and the message a channel would show, then the alert saved after a yes.

## Tools

1. `list_cost_alerts`, to see whether an alert already watches the scope; a change to one goes through `update_cost_alert` instead.
2. `query_costs` with granularity day over the last 45 days and the scope's filter, for the daily median and highest day.
3. `preview_cost_alert` with the threshold type (absolute for an amount a day, or percentageIncrease with comparison period previousDay and a minimum amount), the threshold, the filter, the severity, 45 days and the channel's kind; replay again with a changed threshold until it fires on the spikes the user means and not on normal days.
4. `list_delivery_channels` for the channels' ids. It needs **View members**, which neither the Read only nor the Read and write preset holds: without it, offer the channels an existing alert notifies.
5. `create_cost_alert` with exactly the replayed definition and the channels, after the yes.

## Confirm before

`create_cost_alert` or `update_cost_alert`: show the replay's firings and message, then the name, threshold type and value, filter, severity and channels, and ask. Save nothing without a yes.

## Leaves behind

One cost alert, or a changed one, or nothing when the user says no. The replay covers settled days only and shows what the alert would have done, not what it will do.

Docs: https://docs.costfluent.com/planning/alerts
