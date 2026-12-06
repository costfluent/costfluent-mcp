# Kubernetes idle cost by namespace

## Outcome

Each namespace's cost and idle cost over the window, largest idle first, with its CPU and memory used against requested, and the cluster it runs in.

## Tools

1. `get_kubernetes_efficiency` with level namespace over the last 30 days.
2. `get_kubernetes_efficiency` with level workload and a filter to the top namespace, for the workloads behind it.

## Confirm before

Nothing; it only reads.

## Leaves behind

Nothing. Requests change in the cluster's manifests, never through Costfluent.

Docs: https://docs.costfluent.com/optimization/kubernetes-efficiency
