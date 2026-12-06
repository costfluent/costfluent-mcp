# Commitments that expire soon

## Outcome

Each reservation, savings plan and committed use discount that ends within the window the user names (90 days unless named), with its end date, days left, term, hourly commitment and utilization, earliest first, and the ones already expired.

## Tools

1. `list_commitments` with status expiring, then again with status active to catch those ending later in the window.
2. `list_commitments` with status expired for the ones that ended.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing. Renewing is a purchase in the cloud provider's console, never a Costfluent call.

Docs: https://docs.costfluent.com/optimization/commitments
