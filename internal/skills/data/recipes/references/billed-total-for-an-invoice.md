# Billed total for an invoice

## Outcome

For the month the user names, the billed (unamortized) total per invoice id against the figure the user gives from the invoice, the difference, and where it sits by service.

## Tools

1. `query_costs` with amortize false, the month as start and end date, granularity month, grouped by `InvoiceId`.
2. `query_costs` with amortize false, filtered to the invoice id, grouped by `ServiceName`, to place a difference.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing. A difference is reported, never corrected. `query_costs` counts charges and tax but leaves credits and refunds out, so on an invoice that carries either the totals differ by them: say so, name the difference as unexplained until a saved report that counts credits and refunds confirms it, and offer `build-cost-report` for one.

Docs: https://docs.costfluent.com/reporting/invoice-reconciliation
