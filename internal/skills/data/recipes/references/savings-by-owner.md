# Savings by owner

## Outcome

The open savings findings grouped by owner, each owner's total estimated monthly saving in each currency, and the findings no one owns, largest first. Estimated savings only; verified savings are reported apart.

## Tools

1. `list_savings_items` with tab toReview and sort largestSaving, then each next page until none is left.
2. Group the findings by their owner field yourself; an empty owner is "Unowned".

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing. To give an unowned finding an owner, the user assigns it in the console or asks for `assign_savings_item_owner`, which is its own confirmed write.

Docs: https://docs.costfluent.com/optimization/savings
