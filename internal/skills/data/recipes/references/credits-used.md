# Credits used

## Outcome

The credits applied to the bill each month over the last six months, by provider and service, as negative cost in the report's currency, read from a saved report that counts credits. `query_costs` leaves credits out of every answer, so it never reads them: a credit total from it is unavailable, never zero.

## Tools

1. `list_cost_reports` to find a saved report that counts credits, is filtered to `costs.charge_category = 'Credit'`, measures cost, covers the last six months by month and groups by `ProviderName` then `ServiceName`. A credits report that differs in any of these answers only with that difference named; offer to save one that matches.
2. `get_cost_report_data` for that report; its series and breakdown are the answer.
3. `create_cost_report` when none exists: titled "Credits used", the last six months, a monthly date bin, grouped by `ProviderName` then `ServiceName`, that filter, measure cost, credits counted, chart table, after the yes; then `get_cost_report_data` for it.

## Confirm before

`create_cost_report`: say that credits can only be read through a saved report, show the report it will save, and ask. Without a yes, say the credits are unavailable from the tools and name the console's Credits page.

## Leaves behind

The saved report when the user agreed, or nothing. A grant's balance and runway are read in the console's Credits page; no tool reads them yet.

Docs: https://docs.costfluent.com/planning/credits
