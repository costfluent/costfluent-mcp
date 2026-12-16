# Cost of a pull request

## Outcome

The planned monthly cost change of a pull request's Terraform plan, from Infracost's figures as Costfluent computes them, against the measured change once the apply has been reconciled, and the savings findings already open on the resources it touches.

## Tools

1. `list_cost_estimates` with the repository, to find the pull request's estimate by its number; then `list_cost_estimates` with its cost estimate id for its resources, the planned monthly change and, once its state is reconciled, the measured one and the variance.
2. When the pull request has no estimate yet, or its plan has changed: `costfluent estimate submit` with the workspace, repository, pull request number and Infracost's JSON, after the yes; it prints the estimate's id and planned monthly totals.
3. `list_savings_items` with the estimate's id as cost estimate id, for findings on its resources.

## Confirm before

`costfluent estimate submit` posts the estimate to Costfluent, creating or replacing the pull request's estimate: say so and ask before running it. In GitHub Actions the cost estimate Action posts it instead.

## Leaves behind

One cost estimate on the pull request in Costfluent when it was posted; nothing when it was only read.

Planned and measured are both monthly figures in the estimate's currency; an estimate that is proposed or applied has no measured figure yet, and one that is inconclusive or expired has none: say which, with the outcome that says why an inconclusive one closed.

Docs: https://docs.costfluent.com/developers/cost-estimate-action
