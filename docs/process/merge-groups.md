# Merging in groups

Up to three finished pull requests may be checked at the same time and merged in one operation, as one of GitHub's
[stacked pull requests](https://docs.github.com/en/pull-requests/reference/stacked-pull-requests) (a public preview).
The owner allowed this on 2026-12-30. One at a time stays the normal way, and is always allowed.

## What a group must meet

1. It has two or three pull requests. Each is accepted by its own Reviewer, who wrote nothing in it, with the full
   rubric evaluation posted on it. Nothing in the group waits for a paid run or for the owner.
2. **At most one of them changes anything under `internal/store/migrations/`.** `check-migrations-immutable.sh` compares
   only with `main`, so it can't see one of them edit a migration that another one adds.
3. Every check that ran for a pull request has passed on exactly its head: `go` and `design-docs` always, and any other
   that its files start, such as `rehearse-q13`.
4. One Reviewer merges the group: one who accepted a pull request in it and is the author of none.

## Steps

1. **Order.** The coordinator, the session that hands out the work and the turns to merge, names the group from the
   bottom up, and its merging Reviewer. What others build on goes lowest. The merging Reviewer records this in a comment
   on [#821](https://github.com/blac9216/PriFly/issues/821) that begins with "Group open". **From then on nothing else merges into `main`,** until their comment
   "Group closed" says what merged and what left. Every Reviewer reads the last "Group" comment there before any merge.
   If the merging Reviewer's session ends while the group is open, the coordinator may name another Reviewer to close
   it, in a comment there: one who is the author of none of its pull requests. That one first reads what has merged.
   They merge what is left only if they meet condition 4 too, and otherwise give the group up.
2. **Place.** From the bottom up, each author rebases their own branch, the lowest on `main` and each other one on the
   head below it, without merge commits. They push with `--force-with-lease=<branch>:<old head>`, and point the pull
   request at the branch below. A bound hash is renewed on top of the one below. Another conflict, or a correction that
   the new base needs, may be settled now, as long as no head of the group has been accepted again, if it is small and
   was to be expected from what is below, such as the number of a migration. A conflict is settled inside the commit
   that is being rebased, because the rebase can't go on otherwise. A correction gets a commit of its own. The author
   posts the old and the new head on the pull request, with the files and lines that they settled, and in step 3 its own
   Reviewer reviews those lines as a change: a conflict's in the `git range-diff` of the two heads, a correction's in
   its commit. Anything else takes the pull request out of the group, with everything above it ("Leaving a group").
   Before the stack is created, the merging Reviewer reads on GitHub that each pull request lists only its own commits
   and files. If one lists more, its author points it at `main` and back at the branch below, because GitHub refuses
   that inside a stack. Then the merging Reviewer creates the stack, if there is none yet
   (`POST /repos/{owner}/{repo}/stacks`).
3. **Accept again.** Each Reviewer compares the change before and after (`git range-diff`), and posts the acceptance of
   the new head. If lines were settled in step 2, it has the rubric evaluation for them. An approval that GitHub kept is
   not one.
4. **Merge.** The merging Reviewer reads for themselves that `main` is still the lowest one's base, that every head is
   the accepted one, and that "What a group must meet" holds. They also merge the heads into
   today's `main` locally, one after the other, and read the result before they send anything: a conflict stops the
   merge. If `main` has moved, they go back to step 2. If not, the pull request that conflicts leaves the group. This
   account could bypass the rules, so GitHub's yes proves nothing. Then: `PUT /repos/{owner}/{repo}/pulls/{top}/merge-async`
   with the top head as `sha`, `squash`, and `bypass_rules` false, and its result is read until it is final. If the
   result stays unknown, they read the pull requests and `main`, and send no second request before that settles it.
5. **Look back.** Each new commit on `main` has the same tree as its head, and each issue that should be closed is
   closed. Then comes the "Group closed" comment.

## Leaving a group

If one fails, or needs what step 2 doesn't allow, it leaves with everything above it. If the group is given up, all of
them leave.

1. The merging Reviewer dissolves the stack (`POST /repos/{owner}/{repo}/stacks/{number}/unstack`). This always takes
   out every unmerged pull request, not one alone.
2. Each author of one that leaves rebases only their own commits on `main` (`git rebase --onto`), pushes as in step 2
   above, and points the pull request at `main`. Until both are done, it would merge into the branch below, or bring
   along what is below. **So nobody merges it before its base reads `main` and its diff shows its own change alone.**
3. It is then an ordinary pull request with a new head, which needs its own acceptance and checks.
4. Two that stay become a new stack, and go on from step 3 of "Steps". One that stays alone merges the ordinary way, and
   its merging Reviewer writes "Group closed" first.

**Back to one at a time:** any group under way is given up as above, and no other is started until the owner has
decided, if GitHub changes or ends the preview, if a commit's tree differs from its head's, or if anything reaches
`main` that wasn't accepted and checked.
