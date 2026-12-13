# Backlog Batches

Backlog batches are reviewed documents that become GitHub issues after they merge to `master`.

## Batch format

- Store each batch as `YYYY-MM-DD-short-description.md` in this directory. The filename stem is the batch's GitHub milestone name.
- Keep one canonical `HELIOS-###` identity per story.
- Include a completion tracker row with `Story`, `Title`, `Priority`, `Depends on`, and `Status` columns.
- Define stories with `## HELIOS-###: Story title` headings.
- Group stories under `# Phase N — Phase title` headings.
- Include `**Priority:** P0`, `P1`, or `P2` in each story and keep it consistent with the tracker.
- Include `**Issue type:** Bug`, `Feature`, or `Task` in each story. Bugs receive triage review, features receive architecture and feature-acceptance review, and tasks receive implementation review.
- Keep acceptance criteria in the story section; the complete section becomes the issue body.

## Review and ingestion

1. Create a branch named `backlog/<batch-name>` and add or update one batch file.
2. Cross-reference the proposed stories against `docs/backlog/`, open and closed GitHub issues, existing implementation, and the architecture/design docs.
3. Open a pull request labeled `backlog` and `P0`, `P1`, or `P2` as appropriate. Assign it to the backlog owner.
4. Review scope, acceptance criteria, dependencies, and cross-references in that pull request. Both the native OpenAI reviewer and the Helios review application review these changes.
5. Merge the reviewed batch to `master`.
6. The `Backlog issues` workflow detects changes under `docs/backlog/` and reconciles all batches. Reconciling all batches on every run prevents a newer queued push from dropping a backlog batch when GitHub coalesces pending workflow runs.

The workflow never creates duplicate issues for a story ID already present in an issue title or issue-body marker. It assigns new issues to the configured backlog owner and applies the native issue type plus `story`, issue-type, priority, and phase labels. Stories already marked `Done` in the tracker are created closed with the `completed` label. Every story in a batch is assigned to the batch milestone, including stories that already existed before milestone automation was introduced.

Pull requests must reference their story issue with `Closes #<issue>`. The `PR milestone` workflow uses that reference to assign the PR to the story's milestone. A PR linked to multiple milestones fails so it can be split or explicitly assigned.

## Manual recovery

Run the workflow manually from GitHub Actions while targeting `master` to synchronize all batches, or run locally:

```bash
python3 scripts/backlog/sync_issues.py --all --dry-run
python3 scripts/backlog/sync_issues.py --all
python3 scripts/backlog/sync_issues.py docs/backlog/2026-12-13-execution-foundations.md

# Preview PR milestone inheritance from a closing story issue
python3 scripts/backlog/sync_pr_milestone.py --pr 25 --body 'Closes #27' --dry-run
```

## Review application contract

Generated issues contain these markers:

```text
<!-- helios-story-id: HELIOS-### -->
<!-- helios-backlog-source: docs/backlog/<batch>.md -->
```

Backlog pull requests are identified by changes under `docs/backlog/` and the `backlog` label. The Helios review application can use that boundary to perform story-to-backlog and story-to-implementation cross-reference checks before merge. Until that automation is connected, those checks remain part of manual review.
