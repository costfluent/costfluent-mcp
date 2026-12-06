# A month in one currency

## Outcome

Last month's total per provider in the currency the answer names, and the spend left unconverted in each other currency, in its own currency: never added in, converted at a guessed rate, or counted as zero.

## Tools

1. `query_costs` with date interval lastMonth, granularity month, grouped by `Provider`.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing. Missing rates are set in the console's currency settings.

Docs: https://docs.costfluent.com/currency
