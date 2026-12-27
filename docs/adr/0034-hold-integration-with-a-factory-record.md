# ADR-0034: Hold integration with a Factory record that lifts itself

Status: Proposed
Date: 2026-12-27

## Context

Some work needs a target branch to stay still for a time. [Accepted PRD](../reference/product-requirements.md) §18 binds each Validation Run to exact revisions, and §17 merges each accepted candidate as soon as it is eligible. Neither says how to stop merges for a stated reason, or how to start them again.

The need arose while PriFly was being built. [The owner's answer of 27 December 2026](https://github.com/blac9216/PriFly/issues/38#issuecomment-8124388759) stops all merges from the start of a practice run until the paid run it prepares has ended. Nothing in the design could record that pause, enforce it or end it, so it rests on every participant remembering it.

## Decision Drivers

No merge may slip through between the decision to hold and its effect. A forgotten hold must not stop work indefinitely or lapse unseen. Other work must continue. Factory remains the only workflow authority ([ADR-0007](0007-treat-providers-as-projections.md)), and required provider protections cannot be weakened (PF-GIT-07).

## Considered Options

1. **Rely on exact revisions alone.** A run already names what it tests, and that is enough for ordinary validation. It does not help when the result must still describe the branch afterwards.
2. **Lock the branch at the provider.** This also stops merges made outside Factory. It puts the reason, the end condition and the waiting work where Factory does not control them, needs a permission to change branch rules, and can be left locked by a crash.
3. **Pause the whole Project.** It uses an existing control, and stops implementation and review that are not in the way.
4. **A Factory record that expires by itself.** It cannot be forgotten, but it can lapse in the middle of the run it protects.
5. **A Factory record that lifts on an observed end condition and raises Attention when overdue.**

## Decision

Pause merges into one branch with a Factory record that lifts itself at an observed end (option 5). Use it only when an exact revision is not enough (option 1). Factory arms no further merge for the target from the moment the hold is recorded. The hold is in effect once merges that may already be in flight are reconciled. It lifts when Factory records the end condition. Past its maximum duration it stays in place and the owner is asked. Only the owner lifts it early or extends it. [Git integration](../explanation/git-integration.md#integration-holds) owns the rules.

## Consequences

Accepted candidates can queue behind a hold, and each may need a branch update and new checks before it merges. The maximum duration and the overdue question bound how long that goes unnoticed, not how long it lasts.

A hold does not stop a merge made directly at the provider. Factory reports one to the work that relied on the hold, which must then decide whether its result still applies. A project that needs that stopped too must add a provider rule, which is a separate choice.

Refs: PF-GIT-07, PF-GIT-12, PF-GIT-13, PF-CHG-06, [ADR-0023](0023-integrate-through-qualified-github-pull-requests.md).
