# ADR-0035: Correct predictions by recorded misses with a fixed calculation

Status: Proposed
Date: 2026-12-28

## Context

[Accepted PRD](../reference/product-requirements.md) §11.3 keeps original estimates and has Factory "join actuals for calibration" (§6), and §26 lists estimate accuracy as a metric. Nothing says that a later prediction must use the result. While PriFly was being built, 42 predictions of 50 lines or more could be compared with merged work. How far they missed depended on what they rested on. The 14 that built on code not yet written, or named nothing, came out at about 3.6 times their prediction in the middle, and none below it. The 21 that had read what they built on, or rested on an incomplete draft, missed in both directions, came out at 1.1 times in the middle, and needed about a fifth more lines in total. The 7 with a complete, counted draft were close. The groups were sorted afterwards from the released texts, and other fair sortings move these figures but not their order. The remaining predictions stayed as they were, attempt limits rested on them, and the Project's total limit had to be raised several times, partly for this reason.

[ADR-0017](0017-use-controlled-experiments-for-policy-learning.md) rejects an automatic optimizer that rewrites Factory policy from noisy data. A correction that follows new results by itself has to stay clear of that.

## Decision Drivers

Plans come from outside Factory first ([ADR-0029](0029-admit-external-reviewed-execution-packages.md)), so the mechanism cannot depend on Estimator. The owner must be able to see why a figure changed. The history is short. No calculation may grant authority, move an envelope or loosen a gate.

## Considered Options

1. **A fixed safety factor.** Simple, but it is itself a guess, and it stays wrong when predictions improve.
2. **Leave it to the planner or Estimator.** Each can read past results. But a model may weigh them differently each time, may correct twice or not at all, and external planners are not bound to it.
3. **An Auditor study with a reviewed recommendation each time.** The most careful, and too slow: many items are planned and started between two studies.
4. **Require a trial of every item before release.** It gives the best predictions and costs most of the work itself, and it is impossible while the code an item builds on does not exist.
5. **A fixed, versioned calculation over recorded results,** kept separately for each basis, which must show its proof, and applied beside the original prediction.

## Decision

Correct predictions with a fixed, versioned calculation over recorded results (option 5), kept separately for each kind of basis. The method and its settings are policy, and change only as policy does. The figures it yields are measurements, and follow each new result. A correction may tighten the size check and inform the owner. It changes no envelope, release, item state, Route or acceptance. [Delivery planning](../explanation/delivery-planning.md#learning-from-earlier-predictions) owns the rules. This applies ADR-0017 and does not amend it.

## Consequences

Plans will show larger figures and more, smaller items than their authors proposed. Some items that would have fitted are cut unnecessarily, because the correction describes a group and not the single item: it improves totals more than any one prediction. A past miss with a cause that has since been removed keeps raising figures until it leaves the window. With few results there is no correction, and the plan is only as good as its author. Naming a basis with its proof costs the author work, and most plans for code that does not exist yet will reach the owner with items still to be divided.

Refs: PF-PLAN-14, PF-PLAN-15, PF-PLAN-16, PF-PLAN-17, PF-PLAN-18, PF-MET-05, [ADR-0019](0019-bound-work-by-cumulative-execution-envelope.md).
