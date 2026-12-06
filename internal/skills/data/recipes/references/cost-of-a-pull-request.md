# Cost of a pull request

## Outcome

The planned monthly cost change of a pull request's Terraform plan, from Infracost's figures as Costfluent computes them, and the savings findings already open on the resources it touches.

## Tools

1. `costfluent estimate submit` with the workspace, repository, pull request number and Infracost's JSON, after the yes; it prints the estimate's id and planned monthly totals.
2. `list_savings_items` with the estimate's id, for findings on its resources.

## Confirm before

`costfluent estimate submit` posts the estimate to Costfluent, creating or replacing the pull request's estimate: say so and ask before running it. In GitHub Actions the cost estimate Action posts it instead.

## Leaves behind

One cost estimate on the pull request in Costfluent.

Docs: https://docs.costfluent.com/developers/cost-estimate-action
