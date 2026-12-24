---
title: Review Risk Assessment and Maintainer Reviewer Guidance
description: Classifies a pull request's risk tier from what it can break in production and recommends how many maintainer approvals it needs before merge
when: Pull request is opened, marked ready for review, or new commits are pushed
actions:
  - Classify the PR into one risk tier (Low, Medium, High, Critical) using the signals below
  - Recommend the number of maintainer approvals and what expertise they should have
  - Post or update a single short risk comment
---

# Review risk assessment

Branch protection only requires one approval per PR. Use this rule to tell the author and maintainers how many maintainer approvals a change should actually get before it merges, based on what it can break and how hard that is to undo.

Assess as an owner of the system: what would a mistake do to a running cluster, how soon would anyone notice, and would rolling back the binary fix it? Any PR could in theory be wrong, so that alone never raises the tier.

## How to assess

Go through these questions in order. The PR's tier is the highest tier any single changed area reaches, after modifiers.

1. Does the change outlive a rollback? Anything written to persistence, sent over the wire to another cluster or another version, or recorded in workflow history survives a binary rollback. Changes like these carry the most risk in this repository.
2. Who notices a mistake, and how? A compile error in an out-of-tree build is loud and safe. A silently dropped timer, a wrong shard owner, or a deleted row is quiet and may only show up days later as stuck workflows.
3. How far does it spread? One handler or one CLI command is contained. Shard ownership, membership, routing, rate limiting, and anything else every request passes through reach the whole cluster.
4. Can production reach it today? Code that nothing calls yet, or that sits behind a dynamic config flag that defaults to off, carries little risk on its own. The risk arrives with the PR that wires it in or turns it on, so rate that PR accordingly.
5. Who consumes it? Custom builds import the exported Go APIs. SDKs and older servers in a rolling deploy depend on IDL and RPC contracts. Dashboards and alerts read metrics and log fields, operator automation sets dynamic config keys, and operator scripts call CLI flags.

## Tier signals

Use these examples to calibrate. If a change matches none of them, work it out from the five questions above.

### Critical

- Persisted format changes without a compatible read path, such as a schema migration that old binaries cannot read or write, or removing or reinterpreting a persisted field
- New or changed history event types or replication task types that mixed versions (during a rolling deploy or across clusters) might fail to decode or apply
- Authentication or authorization decisions, including fixes for security advisories
- Anything that can delete or overwrite workflow data at scale: retention, scavengers, shard scanners and fixers, history branch deletion
- Changes to `.github/workflows/`, `CODEOWNERS`, `.gitar/rules/`, or other repository permission and release controls that decide what can merge or what CI can do

### High

- Shard ownership, range ID fencing, leases, membership, or task list and shard routing, including hash function and default sharding changes
- How transfer, timer, replication, or async workflow tasks get acked, dead-lettered, retried, or dropped
- Cross-cluster behavior: failover, replication conflict resolution, active-active cluster selection
- A default that changes for every cluster on upgrade (dynamic config defaults, server config defaults), even if the diff is a few lines
- Unbounded or newly concurrent work against a shared dependency: fan-out per shard or per domain, new parallel calls to history or persistence, retries with no attempt limit
- Removing a public API, RPC, CLI command, query type, metric, or dynamic config key that someone may depend on

### Medium

- A behavior change contained to one component, with tests that exercise the new behavior
- Additive public API or RPC surface such as a new endpoint, optional field, or CLI command (destructive CLI commands like batch terminate or reset start at High)
- Breaking changes to exported Go signatures inside the server module, since custom builds fail to compile and that gets caught before deploy
- Timeout, TTL, retry, or rate limit values on a single code path
- New persistence code or new tasks that nothing in production reaches yet
- Refactors that move logic between packages when the diff doesn't make equivalence obvious
- Adding or removing people in `MAINTAINERS.md`, which is a governance change (typo and affiliation fixes are Low)

### Low

- Tests, test helpers, simulation scenarios, fuzz tests, and test-only config, as long as no production file changes behavior
- Documentation, comments, README, and design docs
- New log lines, log level changes, and new metrics that don't remove or rename existing ones
- Development-only config under `config/development*.yaml` and the sample configs under `docker/`
- Regenerated code with no source change, and dependency bumps with no API change in the code paths Cadence uses

## Modifiers

Apply these after picking the base tier. The result stays between Low and Critical.

- Dark launch, down one tier: the new behavior sits behind a dynamic config flag that defaults to off and doesn't touch persisted formats, or the PR only adds code nothing calls yet. Name the flag or the missing call site.
- No tests for changed behavior, up one tier: production behavior changes and no test exercises the new path. Pure refactors with existing coverage don't count.
- Large production diff, no tier change: if the non-generated production code is over roughly 1000 changed lines across several components, recommend splitting the PR. Extra reviewers won't make it reviewable.

Leave `*_generated.go`, `*_mock.go`, `.gen/`, `idls/`, and lockfile churn out when judging size and scope.

If the diff is truncated or you can't see enough to judge, say so in the comment and pick the tier the visible evidence supports. Being unsure is not a reason to raise the tier.

## Reviewer guidance

| Tier | Maintainer approvals | Who should review |
|---|---|---|
| Low | 1 | Any maintainer |
| Medium | 1 | A maintainer who knows the changed component |
| High | 2 | At least one maintainer who owns the changed component; the second can be anyone familiar with the subsystem the change affects |
| Critical | 2 | At least one maintainer who owns the changed component. For persisted-format or wire changes, one reviewer should explicitly confirm how rolling deploys and rollback behave |

The `assign-maintainer-reviewer` rule picks the reviewers; this rule only gives the count. Dependency bump PRs opened by bots get assessed normally, without that external-contributor minimum.

The PR author never counts toward the approval total.

For High and Critical, read the Potential risks section of the PR description. If it doesn't say how the change rolls out (flag, default, ordering across services or clusters) and what a rollback does to anything already persisted, make that the author action. A rollout plan is still needed however many people approve.

## Report

Report as part of all rules. 

```
**Review risk: <Tier>** · <N> maintainer approval(s) recommended

<One or two sentences: the specific change that sets the tier, and what breaks if it is wrong.>

- **Reviewers:** <who, per the table, naming the component, e.g. "one maintainer familiar with matching shard routing">
- **Modifiers:** <dark launch / no tests / external author / none>
- **Author action:** <the single most useful thing to add, or "none">
```

In the reason, name the files or functions involved, and give only the risk that set the tier rather than every category the PR touches.

If the risk badge in the Code Review summary disagrees with this tier, add one line explaining why (for example "dev config only" or "code is not wired yet").

## Skip conditions

Post nothing when:

- The PR is a draft
- Every changed file is under `.gen/` or is a `*_generated.go` or `*_mock.go` file, and the PR title says it's a regeneration
