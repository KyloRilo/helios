#!/usr/bin/env python3
"""Assign a pull request to the milestone of its linked story issues."""

import argparse
import json
import os
import sys

from sync_issues import CLOSING_ISSUE, run


def fetch_issue(repo, number):
    return json.loads(run(["gh", "api", f"repos/{repo}/issues/{number}"]))


def main():
    parser = argparse.ArgumentParser(description="Sync a pull request milestone from linked story issues")
    parser.add_argument("--repo", default=os.environ.get("GITHUB_REPOSITORY", "KyloRilo/helios"))
    parser.add_argument("--pr", type=int, required=True)
    parser.add_argument("--body", default=os.environ.get("PR_BODY", ""))
    parser.add_argument("--dry-run", action="store_true")
    args = parser.parse_args()

    issue_numbers = sorted({int(value) for value in CLOSING_ISSUE.findall(args.body or "")})
    if not issue_numbers:
        print("No closing issue references found; leaving milestone unchanged.")
        return 0

    milestones = {}
    for number in issue_numbers:
        issue = fetch_issue(args.repo, number)
        if "pull_request" in issue:
            raise ValueError(f"#{number} is a pull request, not a story issue")
        milestone = issue.get("milestone")
        if milestone:
            milestones[milestone["number"]] = milestone

    if not milestones:
        print("Linked issues have no milestone; leaving milestone unchanged.")
        return 0
    if len(milestones) > 1:
        names = ", ".join(sorted(m["title"] for m in milestones.values()))
        raise ValueError(f"linked issues span multiple milestones ({names}); split the PR or set a milestone manually")

    milestone = next(iter(milestones.values()))
    pr = fetch_issue(args.repo, args.pr)
    current = pr.get("milestone") or {}
    if current.get("number") == milestone["number"]:
        print(f"PR #{args.pr} already uses milestone {milestone['title']}")
        return 0

    if args.dry_run:
        print(f"[dry-run] assign PR #{args.pr} to milestone {milestone['title']} (#{milestone['number']})")
        return 0

    run(
        [
            "gh",
            "api",
            "--method",
            "PATCH",
            f"repos/{args.repo}/issues/{args.pr}",
            "-F",
            f"milestone={milestone['number']}",
        ]
    )
    print(f"assigned PR #{args.pr} to milestone {milestone['title']} (#{milestone['number']})")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (RuntimeError, ValueError) as error:
        print(f"error: {error}", file=sys.stderr)
        sys.exit(1)