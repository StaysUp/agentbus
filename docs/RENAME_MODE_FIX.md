# Copy update: preserving file modes across renames

## How AI was used
At first I have asked AI what was the objective with the repo, and to be completly honest if the repo itself was safe. Then I asked potential issues that werent covered by tests or features and he mentioned the file rename issue. Using that info I started investigating and implemented tests that would prove that it was a issue, then i implemented the adjustment that fixed the issue. The last thing that I have done while using AI was to go over the changes to see if the issue was gone, with the confirmation I asked it to improve this Readme file using this as base:

Fixed Copy updates so restrictive file permissions survive when a file is renamed on either side. The issue was found in a documented known limitation, then confirmed by a regression test: the renamed file ended up 0644 instead of the expected 0600.

## Why this needed a fix

Copy updates merge two versions of a workspace: the session's copy and the
person's folder. Git merges file contents and detects renames, but Git does not
store restrictive permission bits such as `0600` or `0400`. AgentBus keeps
those bits in separate checkpoint records, keyed by file path.

That created an identity mismatch during a rename. If the session renamed
`secret.txt` to `private.txt` while the folder changed `secret.txt` to mode
`0600`, Git could merge the content under `private.txt`, but the mode record
still described `secret.txt`. The merged path then fell back to Git's default
mode, typically `0644`, instead of retaining the folder's restrictive mode.
The reverse case could also lose a restrictive mode set by the session when
the folder renamed the file.

## How the issue was found

The repository's own known-limit comment in `isolation/gitupdate.go` described
the gap: mode reconciliation matched paths instead of following Git's rename
detection. Tracing the merge code confirmed that the merge chose restrictive
modes by looking up the same path in the base, session, and folder mode maps.
Existing tests covered mode changes and merges separately, but not a mode
change on one side combined with a rename on the other.

A focused regression test reproduced the bug: the session renamed a file, the
folder changed its mode to `0600`, and the updated copy contained the renamed
file with mode `0644` instead of `0600`. That established the failure as a
specific behavior bug, rather than only a theoretical concern.

## What changed

The update now asks Git for rename-aware raw diffs from the merge base to each
side. It uses those old-path/new-path relationships when comparing the sides'
mode records, so the mode decision follows the file identity through a rename.
The existing three-way rule remains: a side's mode change relative to the base
wins, and when only one side changed it, that side's mode is kept.

Two regression tests cover both directions:

- The session renames the file while the folder changes its mode.
- The folder renames the file while the session changes its mode.

## Validation

The focused isolation tests for both rename directions and existing mode
update behavior passed. `make test` was also attempted, but the run hit its
10-minute test timeout in the unrelated existing test
`TestUpdateInTurnAnEmptyFolderInTheWayGoes` in the isolation package. The
other packages shown in that run passed.
