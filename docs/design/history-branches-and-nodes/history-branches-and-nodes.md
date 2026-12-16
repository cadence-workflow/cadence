# How history is stored?

## Tables

**`history_node`** — one row per event batch on a branch:

| Key | Payload |
|---|---|
| `(shard_id, tree_id, branch_id, node_id, txn_id)` | blob: serialized event batch |

`node_id` is the **first event ID** in that batch. `txn_id` disambiguates overwrites (higher wins).

**`history_tree`** — one row per branch (metadata only):

| Key | Payload |
|---|---|
| `(shard_id, tree_id, branch_id)` | blob: ancestors, info, created time |

## Writes

**New Workflow Run**

`AppendHistoryNodes` will create a new Tree (root branch) with tree_id == run_id (except for reset workflows).

- `history_tree`: branch (random uuid) with empty ancestors
- `history_node`: first event batch (node_id=1)

**Event Updates**

Appends only `history_node`. Tree row is unchanged.

**Fork during Replication**

`ndc.branchManager.prepareVersionHistory` compares incoming versioned history (each event has a version) to local ones:

Find LCA with the incoming history
If IsLCAAppendable → just append to the existing branch (no fork)
Else → diverge after LCA → createNewBranch → `ForkHistoryBranch` with new BranchID → AppendHistoryNodes with the new BranchID

Conflict resolution does **not** delete the losing branch events.

**Fork on ResetWorkflow API**

Reset creates a **new RunID**, then forks history from the base branch.

So:

| | Original run | Reset run |
|---|---|---|
| **RunID** | original UUID | new UUID |
| **TreeID** | original RunID | **same** TreeID (original RunID) |
| **BranchID** | original branch | new branch |

`TreeID` stays equal to the **first** run’s RunID for that history tree, not the reset run’s RunID. Shared history nodes stay under one tree; reset only adds another branch.

## Example: reset, then replication conflict

1. Run `R1` starts on branch `A` with `TreeID = R1`.
2. Reset at event `4` creates run `R2` on branch `B`. It reuses events `1–3` from `A` and writes its own events starting at `4`.
3. During failover, the local and incoming histories for **the same reset run `R2`** diverge. Local `B` has events `6–7` at version `1`; the incoming history has events `6–8` at version `2`. Their last common event is `(5, v1)`, so replication forks `C` at node `6` and writes the incoming batch there. Version `2` wins, so `C` becomes current for `R2`. `B` stays in storage.

```text
TreeID = R1
Each [ ... ] is one stored batch; the first event ID is its node ID.

A (R1): [1,2] -- [3] --+-- [4,5]  original run
                       |
                       +-- reset at node 4
                           B (R2): [4,5] --+-- [6,7]    v1, non-current
                                           |
                                           +-- replication fork at node 6
                                               C (R2): [6,7,8]  v2, current
```

In `history_tree`, all three rows have the same `tree_id`. Their ancestor ranges are:

- `A`: none
- `B`: `A [1, 4)`
- `C`: `A [1, 4)`, then `B [4, 6)`

Ranges are end-exclusive. A read of `R2` follows `C`’s branch token: it reads nodes `1` and `3` from `A`, node `4` from `B`, and node `6` from `C`. Nothing is copied, and `B`’s node `6` is not part of this read. The current-branch pointer is in `R2`’s mutable state, not in `history_tree`.

## Deletion

When a run reaches the end of its retention period, the history cleanup task deletes the run’s **current branch**, not the whole tree. It walks backward through the branch’s ancestor ranges to reclaim nodes that no remaining branch needs.

### Example: deleting branch C

When `R2` expires, the retention task passes `C`’s branch token to `DeleteHistoryBranch`. Assuming `A` and `B` still have `history_tree` rows and no other branch references `C`:

- The `history_tree` row for `C` and its `history_node` batch `[6,7,8]` are deleted.
- The backward walk stops at `B`: its `history_tree` row still exists, so both of its batches (`[4,5]` and `[6,7]`) are preserved, not just the prefix it shared with `C`.
- `A`’s branch row and nodes are unchanged. `B` is not promoted; its history remains in storage even though `R2` has expired.

```text
TreeID = R1 (after deleting C)

A (R1): [1,2] -- [3] --+-- [4,5]  original run
                       |
                       +-- reset at node 4
                           B (R2): [4,5] -- [6,7]  retained; R2 expired
```
