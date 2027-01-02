# git

Git for a coding agent: read-only tools the model calls, opt-in tools that
change the repository, and a report of what each turn changed on disk (#151).

## Tools

| Tool | Hint | Offered |
|---|---|---|
| `git_status` | read-only | always |
| `git_diff` | read-only | always |
| `git_log` | read-only | always |
| `git_commit` | destructive | `Config.Mutations` |
| `git_branch` | destructive | `Config.Mutations` |
| `git_worktree_add`, `git_worktree_remove` | destructive | `Config.WorktreeDir` set |

There is one tool per operation, because approval hints are per `ToolDef`. A
single `git` tool would give a commit the same disposition as a status.

`git_diff` with no target is everything uncommitted against HEAD, staged and
unstaged together, with untracked files listed after it, since `git diff`
leaves them out. With `base` it's the working tree against where HEAD forked
from `base` (their merge base), so new commits on `base` since the fork don't
show up. With `commit` it's that one commit. `Source.Diff` returns the same
text to Go callers, and review (#152) uses it.

Every call runs `git` with pathspecs taken literally. It also turns off the
repository's pager, colour, external diff and textconv drivers, and fsmonitor
hook. The extension refuses a ref that starts with `-` before git sees it. It
also refuses a ref holding anything that no ref, commit id or rev expression
can hold. Every path is confined to `Config.Roots`, and a root can be a
directory inside its repository. `git_commit` runs the repository's commit hooks. That
is one reason it is destructive and off by default.

## Several repositories

`Config.Roots` can span repositories, such as a library and the program that
calls it. Two roots in one repository count as one. A root outside git gets no
git tools, and `New` returns `ErrNoRepository` when every root is.

| Call | With several repositories |
|---|---|
| `git_status`, `git_diff`, `review` | cover all of them, each under a heading |
| `repo` argument | narrows any tool to one, by the name in its heading |
| a relative `path` | starts at the first root, or at `repo` |
| an absolute `path` | picks the repository it is in |
| `git_log`, one `commit`, and every tool that changes something | need `repo`, or a `path` where they take one |
| `/review ... in REPO` | reviews one |
| `Config.MaxOutput` | is shared, so one large diff leaves room for the others |

A repository is named by its directory. Two called `main` are `chakra/main`
and `mcpkit/main`. With one repository the definitions have no `repo`.

## Repositories that appear later

`AddRoot` widens the tools to another directory mid-session, and the host calls
it for `/add-dir` and `add_folder`. The extension also looks again after each
tool call, so it finds a repository made by `git init`, `git clone` or
`git worktree add`. An added folder that is in no repository can hold several,
one directory down. Set `Config.AllowNone` for a workspace that starts with no
repository. It offers no git tools until there is one.

The turn's diff covers such a repository too. In a clone or a worktree, it
starts from the files as they were when the extension found them. In a new
project, which has no remote, every file is new.

## Commits from a linked worktree

A linked worktree's commits go to the original repository, outside the folder a
sandbox allows. `DataDirs` lists the directories git writes there. It leaves out
the repository's hooks, config and files. `surfaces.WorkspaceExtensions` adds
them to `ext/exec`'s `WritePaths`.

## What a turn changed

The extension snapshots the work tree when a turn starts and again when it
ends, and reports the difference three ways. Every surface gets a one-line
summary ("git: this turn changed 3 files (+2 -2); /diff shows it"). `/diff`
shows the patch, and `/diff stat` shows the summary. Code can call
`Extension.LastTurn()`, which has an entry for each repository the turn changed.
`Extension.ChangedThisTurn()` answers yes or no while the turn still runs, and `ChangedFiles()` lists
the files.

A snapshot is a git tree written from a copy of the index, so the user's own
index and files are never touched. If the user staged a change before the
turn, it isn't counted as the turn's. The snapshot sees changes from whatever
wrote the files, a tool or a shell command. It leaves out the files
`.gitignore` leaves out. The blobs it writes remain unreferenced in the object
store until git's gc removes them.

The turn-end half needs the host to say a turn ended. The host does that
through the optional `host.TurnEnder` interface, and calls it for finished,
partial and failed turns alike, since a failed turn's writes happened all the
same.

This reports on version control and restores nothing. `ext/checkpoint` puts
files back, and the two don't share snapshots.

## Review

With `Config.Review` set (`"git": {"review": true}` in a workspace file), the
extension adds a `review` tool and a `/review` command (#152). Both diff a
target and hand the diff to a fresh reviewer agent as its task. The target is
the uncommitted changes by default, `base` for a branch's changes since it
forked, or `commit` for one commit. The reviewer:

- starts with no conversation, only the rubric (`DefaultRubric`, or
  `ReviewConfig.Rubric`) and the diff, so the session under review can't colour
  what it finds (A7 already keeps parent state out);
- gets the session's read-only tools, so it can read the files around a hunk,
  and nothing that writes, and not `review` itself;
- answers under a schema, so the findings come back as data: title, body,
  file, line range, priority 0 to 3 and confidence, plus a verdict.

`/review [base REF | commit REF] [-- instructions]` prints the findings for a
person. The tool returns them as JSON for the model, with the same object as
structured content. A target with no changes says so without asking a model.

The reviewer runs on the session's provider and renders as a sub-agent on
every surface. Both come from the host through the optional
`host.SubAgentUser` interface, which lends an extension the provider, the
read-only tools and the sub-agent event sink.
