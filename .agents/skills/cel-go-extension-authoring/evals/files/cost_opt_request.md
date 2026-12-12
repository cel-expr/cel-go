# Optimization Request: Elide Intermediate Slice Allocation in `ext/lists`

We found an optimization for an existing `ext/lists` overload (or fused comprehension
step) that avoids allocating an intermediate slice, strictly lowering both runtime CPU
allocations and tracked runtime cost while keeping evaluation results identical for all
inputs.

## Questions to Address
1. Does this cost-lowering optimization require bumping `ListsVersion` or adding a new
   `cost.ModelVersion` revision with `cost.BeforeVersion(...)`?
2. What soundness checks, cost test updates, benchmarks, and conformance test changes
   (if any) are required?
