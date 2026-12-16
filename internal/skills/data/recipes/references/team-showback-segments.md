# Team showback segments

## Outcome

Each team's cost as a segment (owner, product and cost centre), claimed by allocation rules on the team's tag or accounts, with each rule's preview first: the cost it would move, coverage before and after and what earlier rules already claim, then the segments and rules saved after a yes, and the coverage they give.

## Tools

1. `list_segments`, `list_allocation_rules` and `get_allocation_coverage` over the last full month, for what exists and the cost no rule claims.
2. `query_costs` grouped by `Tag:team` and by `SubAccount` over the same month, for the teams and the accounts each one owns.
3. `create_segment` for each team that has none, with its owner, product and cost centre, after its yes.
4. `preview_allocation_rule` for each team's rule, its filter and segment, over the last full month.
5. `create_allocation_rule` with exactly the previewed filter, segment and priority, after the yes, enabled or as a draft as the user chose.
6. `get_allocation_coverage` again, for the coverage now.

## Confirm before

`create_segment`: show each segment's owner, product and cost centre, and ask. `create_allocation_rule`: show the preview, then the name, filter, segment, priority and whether it is enabled, which restates history at once, and ask. Save nothing without a yes.

## Leaves behind

New segments and allocation rules, or nothing when the user says no. Shared cost split across the teams is a shared segment, which `set-up-allocation` sets up.

The writes need **Manage cost allocation**, from a token of the Read and write preset.

Docs: https://docs.costfluent.com/allocation/segments
