# Cost by environment

## Outcome

Spend per environment (production, staging, development) from the tag key the organization uses for it, with the share no environment holds, in the answer's currency.

## Tools

1. `query_costs` grouped by `Tag:environment` (or the key the user names, such as `Tag:env`), granularity month, over the last complete month.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing. Spellings that differ (prod, production) can be merged by a virtual tag in Costfluent.

Docs: https://docs.costfluent.com/allocation/virtual-tags
