# AI token budget

## Outcome

A usage budget in `Tokens` over a saved AI report, its monthly amount sized from the last three months of token usage, with budget alert thresholds at the percentages the user picks, and the budget's first state read back.

## Tools

1. `list_cost_reports` to find the saved report the budget measures (an AI report grouped by model, or one the user names).
2. `query_costs` with measure usage, the report's filter and grouped by `UsageUnit`, granularity month over the last three complete months, to size the amount.
3. `create_budget` with measure usage, usage unit Tokens, the report, the amount and the thresholds, after the yes.
4. `list_budgets` to read the new budget's state.

## Confirm before

`create_budget`: show the name, report, amount in tokens, cadence, start date and thresholds, and ask. A usage budget refuses a forecast threshold; say so before asking.

## Leaves behind

One budget in Costfluent. Nothing is deleted or changed in a cloud or AI account.

Docs: https://docs.costfluent.com/planning/budgets
