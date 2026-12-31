# Documentation manifest — as adopted here

This repository follows the `design-docs` skill standard, with the explicit owner-authorized
accepted-PRD exception below. This file records the adopted shape; other framework rules live
in the skill and are not restated here.

## Design set

- docs/reference/product-requirements.md
- docs/explanation/product.md
- docs/explanation/product-lifecycle.md
- docs/explanation/architecture.md
- docs/explanation/domain-model.md
- docs/explanation/pilot.md
- docs/explanation/planning.md
- docs/explanation/engineering-quality.md
- docs/explanation/delivery-planning.md
- docs/explanation/routing-and-capacity.md
- docs/explanation/context-and-code-intelligence.md
- docs/explanation/execution-runtime.md
- docs/explanation/execution.md
- docs/explanation/review.md
- docs/explanation/findings-and-triage.md
- docs/explanation/git-integration.md
- docs/explanation/validation.md
- docs/explanation/change-control.md
- docs/explanation/release-and-closeout.md
- docs/explanation/providers.md
- docs/explanation/persistence-and-durability.md
- docs/explanation/recovery.md
- docs/explanation/upgrades.md
- docs/explanation/experiments-and-metrics.md
- docs/explanation/security.md
- docs/explanation/operator-experience.md
- docs/explanation/risks-and-assumptions.md
- docs/explanation/roadmap.md
- docs/reference/traceability.md
- docs/reference/worker-roles.md
- docs/reference/worker-prompts.md
- docs/reference/state-machines.md
- docs/reference/schemas.md
- docs/reference/api-contract.md
- docs/reference/planning-policy.md
- docs/reference/quality-rubrics.md
- docs/reference/standards-registry.md
- docs/reference/source-register.md
- docs/reference/attack-profiles.md
- docs/reference/acceptance-contract.md
- docs/reference/provider-operation-profiles.md
- docs/reference/bundle-inspection.md
- docs/reference/product-acceptance.md
- docs/reference/conformance.md
- docs/reference/deployment-parameters.md
- docs/reference/design-governance.md
- docs/adr/
- docs/rationale/
- CONTEXT.md

## Diátaxis directories

tutorials: docs/tutorials/ · how-to: docs/how-to/ · reference: docs/reference/ · explanation: docs/explanation/
Index: docs/README.md

Tutorials and operational recipes are intentionally empty until executable product behavior exists.
The design specifies their future obligations without publishing fictional runbooks.

## ADRs

Directory: docs/adr/ · Range in use: 0001–0035 · Normalisation ADR: none — all ADRs created post-adoption
Index markers: `<!-- adr-index:start -->` / `<!-- adr-index:end -->` in docs/adr/README.md

## Rationale areas

<!-- No rationale areas are declared before code exists. Add an area and its file before introducing any # why: pointer. -->

## Glossary

CONTEXT.md at repo root · domain model: docs/explanation/domain-model.md

## CI

After checkout, the `design-docs` job runs these sixteen steps, in this order, in:
.github/workflows/docs-checks.yml (always-report)

1. `scripts/ci/check-mode-enforcement.sh` — file-mode enforcement probe.
2. `check-pointers.sh` — rationale-index pointers resolve.
3. `adr-index.sh --check` — the ADR index matches the ADR files.
4. `audit.sh` — the mechanical design-doc audit.
5. `check-links.sh` — repository-relative Markdown links and fragments resolve.
6. `test-check-links.sh` — link-checker regression tests.
7. `check-go-digest.sh` — the register's Go toolchain row matches `GO_ARCHIVE_SHA256`.
8. `test-check-go-digest.sh` — Go digest checker regression tests.
9. `check-register-pins.sh` — the register's rows match the pins they restate.
10. `test-check-register-pins.sh` — register pin checker regression tests.
11. `scripts/process/test-check-readiness.sh` — readiness-checker regression tests.
12. `scripts/process/check-pr-body.sh` — the pull request's own body has the readiness shape.
13. `scripts/qualification/early/test-preflight.sh` — early-probe preflight self-test.
14. `scripts/qualification/preflight/test-preflight.sh` — live-run preflight self-test.
15. `check-ci-agreement.sh` — workflow steps and their documentation rows agree.
16. `test-check-ci-agreement.sh` — agreement checker regression tests.

Scripts source: the path shown in each entry; an entry naming a bare basename is under
scripts/docs/. This list, its order and its spelled-out count are checked against the
workflow file by step 15.

Mechanical checks do not establish semantic quality, product qualification or owner authority.
Applicable pinned quality profiles, exact source traceability and independent scenario review
are separate evidence obligations.

## Design path

Durable decisions follow owner direction/interrogation, canonical design recording, and independent
repository review; delivery planning then materializes only released scope. Architectural changes
require new ADRs and all affected canonical documents in the same change. Accepted decision bodies
are immutable. Transient specs, plans, interrogation records, research/audit reports and duplicate
PRD copies are not committed.

The owner's explicit acceptance and placement instruction establishes
`docs/reference/product-requirements.md` as the single canonical product requirements baseline,
an intentional exception to the framework's prohibition on committing specs. It is an accepted
outcome, not deliberation. Focused docs decompose it without independently changing its meaning.
The owner maintains product acceptance authority; a product-requirement change updates the PRD,
affected decomposition and traceability together through owner approval and independent review.
See `docs/reference/design-governance.md` for conflicts and phase-release limits.

The product summary lives in `docs/explanation/product.md`; choreography in
`docs/explanation/product-lifecycle.md`; source and obligation navigation in
`docs/reference/traceability.md`; external engineering sources/rubrics in the standards registry
and quality inventory; implementation guarantee oracles in `docs/reference/conformance.md`.
Each subsystem owns its detailed contract. Adopted under ADR-0001.
