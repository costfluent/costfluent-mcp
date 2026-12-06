# AI spend by model and token type

## Outcome

AI spend over the window broken down by model and then by token type (input, output, cached), with each model's share, in the answer's currency, and the usage in `Tokens` beside it.

## Tools

1. `query_costs` grouped by `Tag:ai:model` then `Tag:ai:token_type`, filtered to `costs.category = 'AI and Machine Learning'`, granularity month.
2. `query_costs` with measure usage, grouped by `Tag:ai:model` and `UsageUnit`, for the token counts.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing; it offers `build-cost-report` to save the breakdown as a report, or `build-dashboard` to put it beside the AI spend dashboard.

Docs: https://docs.costfluent.com/reporting/dashboards
