# kil

Currently, to `kill -9` a process, I run `ps | grep` and then `kill -9` by hand.

I want a `kil` command that kills processes by PID or by matching string.

Ideally:

```sh
kil <string>
```

filters the process list in real time, and I can kill every process shown on
screen at once.

Using fzf is fine, and so is writing it from scratch in Go.

## Fixing issues

- Fix only what changes kil's behaviour for its user: a review finding that
  does not is left as it is. Fixing every finding until a review found
  nothing grew kil from about 1,000 lines to over 5,000, mostly for cases its
  user never meets.

## Decisions

- Killing everything shown is done with `Alt-A` followed by `Enter`, not
  with `Enter` alone. `Alt-A` selects every row that matches the query,
  including rows scrolled off screen, as fzf's `select-all` does under
  `--multi` with no limit. Pressed when every row in the list is selected,
  it deselects them all, including pinned rows that no longer match the
  query. `Enter` only signals the selected rows, or the cursor
  row when nothing is selected, so that pressing `Enter` mid-filter cannot
  kill a large, unintended set of processes.
- Selected processes are pinned to the top of the list and stay on screen
  when the query no longer matches them. fzf keeps such selections hidden
  and still prints them on `Enter`, so the fzf-based version cleared every
  selection on a query change instead, which made selecting across several
  queries impossible. This is why kil is written in Go rather than wrapping
  fzf.
- kil was rewritten to stay small. Dropped on purpose: `--timeout`, `Ctrl-Z`,
  pidfd, grapheme-cluster editing and Unicode width rules, the 300 ms wait
  before `Enter`, signalling only rows drawn on screen, and the `Alt-H` help.
  Each handled a rare case at a large cost in code.
- Matching uses fzf's own algorithm (`github.com/junegunn/fzf/src/algo`), so
  queries behave as in fzf. That package is not a stable API, so the fzf
  version is pinned in `go.mod`.
- The query is edited with readline's keys, so `Ctrl-A` moves to the start of
  the query and `Ctrl-K` deletes to its end, as in a shell. Select-all is
  therefore `Alt-A`, and moving up is `Up` / `Ctrl-P`.
- Rows show `PID USER ARGS` from one `ps -o pid=,ppid=,user=,args=` run, the
  command line last as it contains spaces. The PID and USER columns stay on
  screen when a match is past the right edge, so the user can tell which
  process a row is. On Linux the user column is widened (`user:64`), as
  procps cuts names to 8 characters; ps on macOS does not cut them and
  rejects a width.
- Before each signal, kil runs `ps` for the PID and skips the process if its
  user or command line changed or it exited, so that a reused PID is not
  signalled. The PPID is not compared: killing a parent reparents its
  children, and a child selected with its parent must still be signalled.
- Control characters, bidirectional controls, line and paragraph
  separators, and invalid UTF-8 in a ps line are shown as `?`. ps on macOS
  prints command lines as they are, so a process could otherwise send escape
  sequences to the terminal or make its line read as another one.
- `kil :PORT` runs `lsof -n -P -t -sTCP:LISTEN -iTCP:PORT` and lists the
  holders in the picker rather than killing them at once, as fkill does, so
  the user sees what is killed. lsof ships with macOS and Ubuntu; it is
  missing from minimal container images, where `kil :PORT` reports that
  lsof failed.
- While picking, kil catches `SIGINT`, `SIGTERM`, and `SIGHUP`, restores the
  terminal, and ends with 128 plus the signal's number, rather than leave the
  terminal in raw mode.
- Tests that signal processes run kil in exact mode with a unique tag: matched
  fuzzily, a tag also matched long command lines of the user's other
  processes, which a test pressing `Alt-A` and `Enter` could kill.
