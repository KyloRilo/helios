#!/usr/bin/env python3
"""Parse reviewed backlog batches and synchronize them to GitHub issues."""

import argparse
import json
import os
import re
import subprocess
import sys
from dataclasses import dataclass
from pathlib import Path

STORY_HEADING = re.compile(r"^##\s+(HELIOS-\d+):\s*(.+?)\s*$", re.MULTILINE)
PHASE_HEADING = re.compile(r"^#{1,2}\s+Phase\s+(\d+)\b[^\n]*$", re.MULTILINE)
HORIZONTAL_RULE = re.compile(r"^---\s*$", re.MULTILINE)
TITLE_ID = re.compile(r"^(HELIOS-\d+):")
STORY_ID = re.compile(r"^HELIOS-\d+$")
MARKER = re.compile(r"<!--\s*helios-story-id:\s*(HELIOS-\d+)\s*-->")
CLOSING_ISSUE = re.compile(r"(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)\s+#(\d+)")

LABEL_DEFINITIONS = {
    "story": ("0E8A16", "Backlog story"),
    "backlog": ("0052CC", "Backlog batch"),
    "P0": ("B60205", "Blocking"),
    "P1": ("D93F0B", "Required for the iteration"),
    "P2": ("FBCA04", "Hardening"),
    "type:bug": ("D73A4A", "Bug triage and corrective review"),
    "type:feature": ("0075CA", "Feature architecture and acceptance review"),
    "type:task": ("FBCA04", "Implementation task"),
}

ISSUE_TYPES = {
    "bug": ("Bug", "type:bug", "triage"),
    "feature": ("Feature", "type:feature", "architecture-and-feature-acceptance"),
    "task": ("Task", "type:task", "implementation"),
}


@dataclass(frozen=True)
class Story:
    story_id: str
    title: str
    body: str
    priority: str
    issue_type: str
    phase: str
    depends_on: str
    dependency_ids: tuple
    source: Path

    @property
    def labels(self):
        labels = ["story", self.priority, ISSUE_TYPES[self.issue_type][1]]
        if self.phase:
            labels.append(f"phase-{self.phase}")
        return labels

    @property
    def review_route(self):
        return ISSUE_TYPES[self.issue_type][2]

    @property
    def issue_title(self):
        return f"{self.story_id}: {self.title}"

    @property
    def milestone_title(self):
        return milestone_title(self.source)

    def as_dict(self):
        return {
            "id": self.story_id,
            "title": self.title,
            "priority": self.priority,
            "issue_type": self.issue_type,
            "review_route": self.review_route,
            "phase": self.phase,
            "depends_on": self.depends_on,
            "dependency_ids": list(self.dependency_ids),
            "labels": self.labels,
            "milestone": self.milestone_title,
            "source": relative_source(self.source),
        }


def run(args):
    """Run a command without a shell and surface failures with context."""
    try:
        result = subprocess.run(args, text=True, capture_output=True, check=False, shell=False)
    except FileNotFoundError as error:
        raise RuntimeError(f"required command not found: {args[0]}") from error
    except OSError as error:
        raise RuntimeError(f"could not execute {' '.join(args)}: {error}") from error
    if result.returncode != 0:
        message = result.stderr.strip() or result.stdout.strip() or "no output"
        raise RuntimeError(
            f"command failed with exit code {result.returncode}: {' '.join(args)}\n{message}"
        )
    return result.stdout.strip()


def relative_source(path):
    try:
        return path.resolve().relative_to(Path.cwd().resolve()).as_posix()
    except ValueError:
        return path.as_posix()


def milestone_title(path):
    """Use the backlog filename stem as the stable milestone identity."""
    return path.stem


def parse_story_index(text):
    entries = {}
    for line in text.splitlines():
        cells = [cell.strip() for cell in line.strip().strip("|").split("|")]
        if len(cells) != 4 or not re.fullmatch(r"HELIOS-\d+", cells[0]):
            continue
        story_id = cells[0]
        if story_id in entries:
            raise ValueError(f"duplicate story index row for {story_id}")
        entries[story_id] = {
            "title": cells[1],
            "priority": cells[2],
            "depends_on": cells[3],
        }
    return entries


def parse_dependency_ids(value):
    if value == "—":
        return ()
    parts = [part.strip() for part in value.split(",")]
    if not parts or any(not STORY_ID.fullmatch(part) for part in parts):
        raise ValueError(f"invalid dependency list: {value}")
    return tuple(sorted(set(parts), key=lambda item: int(item.split("-")[1])))


def validate_dependency_graph(stories):
    by_id = {story.story_id: story for story in stories}
    for story in stories:
        unknown = [dependency for dependency in story.dependency_ids if dependency not in by_id]
        if unknown:
            raise ValueError(f"{story.source}: {story.story_id} depends on unknown stories: {', '.join(unknown)}")

    visiting = set()
    visited = set()

    def visit(story_id):
        if story_id in visited:
            return
        if story_id in visiting:
            raise ValueError(f"dependency cycle includes {story_id}")
        visiting.add(story_id)
        for dependency in by_id[story_id].dependency_ids:
            visit(dependency)
        visiting.remove(story_id)
        visited.add(story_id)

    for story in stories:
        visit(story.story_id)


def phase_for(text, position):
    matches = list(PHASE_HEADING.finditer(text, 0, position))
    return matches[-1].group(1) if matches else ""


def section_end(text, start, next_story):
    candidates = [next_story if next_story is not None else len(text), len(text)]
    next_phase = re.search(r"^#\s+Phase\s+\d+\b", text[start:], re.MULTILINE)
    if next_phase:
        candidates.append(start + next_phase.start())
    rule = HORIZONTAL_RULE.search(text, start)
    if rule:
        candidates.append(rule.start())
    return min(candidates)


def parse_backlog(path):
    text = path.read_text()
    headings = list(STORY_HEADING.finditer(text))
    if not headings:
        return []

    story_index = parse_story_index(text)
    stories = []
    seen = set()
    for index, heading in enumerate(headings):
        story_id = heading.group(1)
        if story_id in seen:
            raise ValueError(f"{path}: duplicate story {story_id}")
        seen.add(story_id)

        next_story = headings[index + 1].start() if index + 1 < len(headings) else None
        end = section_end(text, heading.end(), next_story)
        body = text[heading.end():end].strip()

        if story_id not in story_index:
            raise ValueError(f"{path}: {story_id} is missing a story index row")
        entry = story_index[story_id]

        priority_match = re.search(r"^\*\*Priority:\*\*\s*(P[0-2])\s*$", body, re.MULTILINE)
        if not priority_match:
            raise ValueError(f"{path}: {story_id} has invalid or missing priority")
        priority = priority_match.group(1)
        if entry["priority"] != priority:
            raise ValueError(f"{path}: {story_id} priority disagrees with story index")

        issue_type_match = re.search(r"^\*\*Issue type:\*\*\s*(Bug|Feature|Task)\s*$", body, re.MULTILINE)
        if not issue_type_match:
            raise ValueError(f"{path}: {story_id} is missing **Issue type:** Bug, Feature, or Task")
        issue_type = issue_type_match.group(1).lower()

        title = heading.group(2).strip()
        if not title or len(title) > 240:
            raise ValueError(f"{path}: {story_id} title is empty or too long")
        if entry["title"] != title:
            raise ValueError(f"{path}: {story_id} title disagrees with story index")

        depends_on = entry["depends_on"]
        try:
            dependency_ids = parse_dependency_ids(depends_on)
        except ValueError as error:
            raise ValueError(f"{path}: {story_id} {error}") from error

        stories.append(
            Story(
                story_id=story_id,
                title=title,
                body=body,
                priority=priority,
                issue_type=issue_type,
                phase=phase_for(text, heading.start()),
                depends_on=depends_on,
                dependency_ids=dependency_ids,
                source=path,
            )
        )

    if set(story_index) != seen:
        extras = sorted(set(story_index) - seen)
        raise ValueError(f"{path}: story index rows without matching story headings: {', '.join(extras)}")
    return stories


def issue_body(story):
    source = relative_source(story.source)
    phase = f"Phase {story.phase}" if story.phase else "Not assigned"
    return f"""<!-- helios-story-id: {story.story_id} -->
<!-- helios-backlog-source: {source} -->
<!-- helios-milestone: {story.milestone_title} -->
<!-- helios-issue-type: {ISSUE_TYPES[story.issue_type][0]} -->
<!-- helios-review-route: {story.review_route} -->

{story.body}

---

## Source and delivery

- **Backlog batch:** `{story.source.stem}`
- **Milestone:** `{story.milestone_title}`
- **Issue type:** {ISSUE_TYPES[story.issue_type][0]}
- **Review route:** {story.review_route}
- **Source:** `{source}`
- **Phase:** {phase}
- **Depends on:** {story.depends_on}

This issue is generated from the reviewed backlog. Keep the backlog batch as the source of truth for story scope and acceptance criteria. GitHub Issues are the source of truth for completion state.

Implement this story in its own branch and pull request assigned to the backlog owner. Link the pull request to this issue with `Closes #<issue>`, apply the issue labels to the pull request, and address automated review feedback before merge.
"""


def existing_stories(repo):
    """Return every issue keyed by story marker or canonical title."""
    found = {}
    cursor = None
    owner, name = repo.split("/", 1)
    query = """
query($owner:String!, $repo:String!, $cursor:String) {
  repository(owner:$owner, name:$repo) {
    issues(first:100, after:$cursor, states:[OPEN,CLOSED], orderBy:{field:CREATED_AT, direction:ASC}) {
      pageInfo { hasNextPage endCursor }
      nodes {
        id
        number
        title
        body
        state
        url
        issueType { name }
        milestone { number title }
        labels(first:100) { nodes { name } }
      }
    }
  }
}
"""
    while True:
        args = [
            "gh",
            "api",
            "graphql",
            "-f",
            f"query={query}",
            "-f",
            f"owner={owner}",
            "-f",
            f"repo={name}",
        ]
        if cursor:
            args.extend(["-f", f"cursor={cursor}"])
        else:
            args.extend(["-f", "cursor="])
        page = json.loads(run(args))["data"]["repository"]["issues"]
        for issue in page["nodes"]:
            issue["node_id"] = issue["id"]
            ids = set(MARKER.findall(issue.get("body") or ""))
            title_match = TITLE_ID.match(issue.get("title") or "")
            if title_match:
                ids.add(title_match.group(1))
            for story_id in ids:
                found.setdefault(story_id, []).append(issue)
        if not page["pageInfo"]["hasNextPage"]:
            break
        cursor = page["pageInfo"]["endCursor"]
    return found


def ensure_milestone(repo, title, dry_run):
    """Create or update the milestone associated with one backlog batch."""
    if dry_run:
        print(f"[dry-run] ensure milestone {title}")
        return None

    for page in range(1, sys.maxsize):
        output = run(
            [
                "gh",
                "api",
                "--method",
                "GET",
                f"repos/{repo}/milestones",
                "-f",
                "state=all",
                "-F",
                "per_page=100",
                "-F",
                f"page={page}",
            ]
        )
        milestones = json.loads(output)
        for milestone in milestones:
            if milestone.get("title") == title:
                return milestone["number"]
        if len(milestones) < 100:
            break

    description = f"Backlog batch `{title}` from `docs/backlog/`. Story issues and their pull requests are tracked in this milestone."
    output = run(
        [
            "gh",
            "api",
            "--method",
            "POST",
            f"repos/{repo}/milestones",
            "-f",
            f"title={title}",
            "-f",
            f"description={description}",
        ]
    )
    milestone = json.loads(output)
    print(f"created milestone {title}: #{milestone['number']}")
    return milestone["number"]


def set_issue_milestone(repo, issue, milestone_number, dry_run):
    current = issue.get("milestone") or {}
    if current.get("number") == milestone_number:
        return False
    if dry_run:
        print(f"[dry-run] assign #{issue['number']} to milestone #{milestone_number}")
        return True

    run(
        [
            "gh",
            "api",
            "--method",
            "PATCH",
            f"repos/{repo}/issues/{issue['number']}",
            "-F",
            f"milestone={milestone_number}",
        ]
    )
    print(f"assigned #{issue['number']} to milestone #{milestone_number}")
    return True


def reconcile_generated_issue(repo, issue, story, dry_run):
    """Refresh managed content without changing GitHub-owned issue state."""
    body = issue.get("body") or ""
    marker = f"<!-- helios-story-id: {story.story_id} -->"
    title_match = TITLE_ID.match(issue.get("title") or "")
    is_legacy_story = (
        title_match
        and title_match.group(1) == story.story_id
        and ("## Backlog dependencies" in body or "docs/stories.md" in body)
    )
    if marker not in body and not is_legacy_story:
        print(f"skip reconciliation for non-managed #{issue['number']}")
        return

    desired_body = issue_body(story)
    desired_title = story.issue_title
    if marker not in body:
        action = "adopt legacy story"
    else:
        action = "refresh generated content"
    if issue.get("title") != desired_title or body != desired_body:
        if dry_run:
            print(f"[dry-run] {action} for #{issue['number']} (state unchanged)")
        else:
            run(
                [
                    "gh",
                    "api",
                    "--method",
                    "PATCH",
                    f"repos/{repo}/issues/{issue['number']}",
                    "-f",
                    f"title={desired_title}",
                    "-f",
                    f"body={desired_body}",
                ]
            )
            print(f"{action} for #{issue['number']} (state unchanged)")


def sync_issue_labels(repo, issue, stories, dry_run):
    desired = {label for story in stories for label in story.labels}
    current = {label["name"] for label in (issue.get("labels") or {}).get("nodes", [])}
    managed = {"story", "completed", "P0", "P1", "P2", *(config[1] for config in ISSUE_TYPES.values())}
    managed.update(label for label in current if label.startswith("phase-"))
    stale = sorted((current & managed) - desired)
    missing = sorted(desired - current)
    for label in stale:
        if dry_run:
            print(f"[dry-run] remove {label} from #{issue['number']}")
            continue
        run(["gh", "issue", "edit", str(issue["number"]), "--repo", repo, "--remove-label", label])
    for label in missing:
        if dry_run:
            print(f"[dry-run] add {label} to #{issue['number']}")
            continue
        run(["gh", "issue", "edit", str(issue["number"]), "--repo", repo, "--add-label", label])
    if stale or missing:
        print(f"labels synchronized for #{issue['number']}")


def issue_types(repo):
    """Return native GitHub issue types by lowercase name."""
    output = run(
        [
            "gh",
            "api",
            "graphql",
            "-f",
            "query=query($owner:String!, $repo:String!) { repository(owner:$owner, name:$repo) { issueTypes(first: 50) { nodes { id name } } } }",
            "-f",
            f"owner={repo.split('/')[0]}",
            "-f",
            f"repo={repo.split('/')[1]}",
        ]
    )
    nodes = json.loads(output)["data"]["repository"]["issueTypes"]["nodes"]
    return {node["name"].lower(): node["id"] for node in nodes}


def set_issue_type(repo, issue, issue_type, type_ids, dry_run):
    current = issue.get("issueType") or {}
    expected = ISSUE_TYPES[issue_type][0]
    if current.get("name") == expected:
        return False
    if dry_run:
        print(f"[dry-run] set #{issue['number']} issue type to {expected}")
        return True

    run(
        [
            "gh",
            "api",
            "graphql",
            "-f",
            "query=mutation($issue:ID!, $type:ID!) { updateIssue(input:{id:$issue, issueTypeId:$type}) { issue { number issueType { name } } } }",
            "-f",
            f"issue={issue['node_id']}",
            "-f",
            f"type={type_ids[issue_type]}",
        ]
    )
    print(f"set #{issue['number']} issue type to {expected}")
    return True


def ensure_label(repo, name, dry_run):
    color, description = LABEL_DEFINITIONS.get(name, ("5319E7", "Backlog phase"))
    if dry_run:
        print(f"[dry-run] ensure label {name}")
        return
    run(
        [
            "gh",
            "label",
            "create",
            name,
            "--repo",
            repo,
            "--color",
            color,
            "--description",
            description,
            "--force",
        ]
    )


def create_issue(repo, assignee, story, milestone_number, dry_run):
    labels = ", ".join(story.labels)
    if dry_run:
        owner = f", assignee={assignee}" if assignee else ""
        milestone = story.milestone_title if milestone_number is None else f"#{milestone_number}"
        print(f"[dry-run] create {story.issue_title} [{labels}{owner}] in {milestone} as open")
        return None

    command = [
        "gh",
        "issue",
        "create",
        "--repo",
        repo,
        "--title",
        story.issue_title,
        "--body",
        issue_body(story),
    ]
    if assignee:
        command.extend(["--assignee", assignee])
    for label in story.labels:
        command.extend(["--label", label])
    if milestone_number is not None:
        command.extend(["--milestone", story.milestone_title])
    url = run(command)
    print(f"created {story.story_id}: {url}")

    issue_number = int(url.rstrip("/").split("/")[-1])
    issue = json.loads(run(["gh", "api", f"repos/{repo}/issues/{issue_number}"]))
    set_issue_type(repo, issue, story.issue_type, issue_types(repo), dry_run)
    return url


def main():
    parser = argparse.ArgumentParser(description="Synchronize reviewed Helios backlog batches to GitHub issues")
    parser.add_argument("files", nargs="*", type=Path, help="backlog markdown files to synchronize")
    parser.add_argument("--all", action="store_true", help="synchronize every batch in the backlog directory")
    parser.add_argument("--backlog-dir", type=Path, default=Path("docs/backlog"))
    parser.add_argument("--repo", default=os.environ.get("GITHUB_REPOSITORY", "KyloRilo/helios"))
    parser.add_argument("--assignee", default=os.environ.get("BACKLOG_ASSIGNEE", "KyloRilo"))
    parser.add_argument("--dry-run", action="store_true", help="show changes without mutating GitHub")
    parser.add_argument("--list", action="store_true", help="print parsed stories as JSON without contacting GitHub")
    args = parser.parse_args()

    if args.all and args.files:
        parser.error("pass either --all or individual files, not both")
    if args.list and (args.all or args.files or args.dry_run):
        parser.error("--list cannot be combined with --all, files, or --dry-run")

    files = args.files
    if args.all:
        files = sorted(args.backlog_dir.glob("*.md"))
    if not files:
        files = sorted(args.backlog_dir.glob("*.md"))

    files = [
        path
        for path in files
        if path.name.lower() != "readme.md" and path.is_file()
    ]

    stories = []
    for path in files:
        stories.extend(parse_backlog(path))

    duplicate_ids = sorted(
        {story.story_id for story in stories if sum(s.story_id == story.story_id for s in stories) > 1}
    )
    if duplicate_ids:
        raise ValueError(f"duplicate story IDs in selected batches: {', '.join(duplicate_ids)}")

    validate_dependency_graph(stories)

    if args.list:
        print(json.dumps([story.as_dict() for story in stories], indent=2))
        return 0
    if not stories:
        print("No stories to synchronize.")
        return 0

    existing = existing_stories(args.repo)
    labels = sorted({label for story in stories for label in story.labels})
    for label in labels:
        ensure_label(args.repo, label, args.dry_run)

    milestones = {}
    for source in sorted({story.source for story in stories}):
        title = milestone_title(source)
        milestones[source] = ensure_milestone(args.repo, title, args.dry_run)

    type_ids = issue_types(args.repo)
    type_targets = {}
    label_targets = {}

    milestone_targets = {}
    for story in sorted(stories, key=lambda item: int(item.story_id.split("-")[1])):
        matches = existing.get(story.story_id, [])
        if matches:
            refs = ", ".join(f"#{issue['number']} ({issue['state']})" for issue in matches)
            print(f"skip {story.story_id}: already tracked by {refs}")
            milestone_number = milestones[story.source]
            if milestone_number is not None:
                for issue in matches:
                    milestone_targets[issue["number"]] = (issue, milestone_number)
            for issue in matches:
                type_targets.setdefault(issue["number"], (issue, set()))[1].add(story.issue_type)
                label_targets.setdefault(issue["number"], (issue, []))[1].append(story)
            continue
        create_issue(args.repo, args.assignee, story, milestones[story.source], args.dry_run)

    for _, (issue, milestone_number) in sorted(milestone_targets.items()):
        set_issue_milestone(args.repo, issue, milestone_number, args.dry_run)
    for issue_number, (issue, types) in sorted(type_targets.items()):
        issue_type = types.pop() if len(types) == 1 else "task"
        set_issue_type(args.repo, issue, issue_type, type_ids, args.dry_run)
        sync_issue_labels(args.repo, issue, label_targets[issue_number][1], args.dry_run)
        if len(label_targets[issue_number][1]) == 1:
            reconcile_generated_issue(args.repo, issue, label_targets[issue_number][1][0], args.dry_run)
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (RuntimeError, ValueError) as error:
        print(f"error: {error}", file=sys.stderr)
        sys.exit(1)