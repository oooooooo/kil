# kil

An fzf-like process killer: find processes interactively and kill them.

Instead of the usual `ps | grep <name>` followed by `kill -9 <pid>`, just run:

```sh
kil <query>
```

The process list is filtered in real time as you type, with fzf's matching
algorithm built in: fzf itself is not needed. Press **Enter** and the selected
processes are killed. Selected processes stay on screen even when the query no
longer matches them, so you can select under one query, change the query, and
select more.

## Installation

```sh
go install github.com/oooooooo/kil@latest
```

`kil` runs on Linux and macOS. It needs `ps`, and `lsof` for `kil :PORT`.

## Usage

```sh
kil                    # browse all processes
kil node               # start with "node" as the initial query
kil node dev           # arguments are joined into one query: "node dev"
kil -e node            # exact match: only lines that contain "node"
kil -s TERM node       # send SIGTERM instead of SIGKILL (also --signal=15)
kil -s 0 node          # signal 0 sends nothing: a dry run
kil :3000              # only the processes listening on TCP port 3000
kil -- -zsh            # use -- when the query starts with "-"
kil --help             # show usage
kil -v                 # show the version (also --version)
```

### Query syntax

The query uses fzf's search syntax. Terms separated by spaces must all match.

| Query | Matches lines that |
| --- | --- |
| `node` | contain `n`, `o`, `d`, `e` in this order (fuzzy; also matches `polkitd --no-debug`) |
| `'node` | contain `node` |
| `'node'` | contain `node` as a whole word |
| `.js$` | end with `.js` |
| `^node` | start with `node` (rarely useful: lines start with the PID) |
| `!node` | do not contain `node` |
| `!'nde` | do not fuzzy-match `nde` |
| `node \| python` | match `node` or `python` |
| `'npm\ run` | contain `npm run`, with the space (`\` escapes it; without `'` the term is fuzzy) |

A term with an uppercase letter is case sensitive; other terms are not.

With `-e` / `--exact`, plain terms match exactly as with fzf `--exact`, and a
leading `'` makes a term fuzzy instead.

### Keys

| Key | Action |
| --- | --- |
| type | Filter the process list |
| `Up` / `Down` | Move the cursor (also `Ctrl-P` / `Ctrl-N`) |
| `Tab` / `Shift-Tab` | Select or deselect the row under the cursor and move down / up |
| `Alt-A` | Select every row that matches the query, including rows scrolled off screen; when all rows in the list are selected, deselect them all, including selected rows that no longer match the query |
| `Enter` | Signal the selected rows, or the row under the cursor if none are selected |
| `Ctrl-R` | Read the process list again, keeping the query and the selections |
| `Esc` / `Ctrl-C` | Quit without signalling |

The query is edited with readline's keys: `Ctrl-A` / `Ctrl-E` (or `Home` /
`End`), `Ctrl-B` / `Ctrl-F` (or `Left` / `Right`), `Ctrl-U`, `Ctrl-K`,
`Ctrl-W`, `Backspace`, and `Delete` / `Ctrl-D`.

Each process is reported as `sent SIGKILL:` (or the signal chosen) on stdout,
or as `skipped:` or `failed:` with the reason on stderr.

### Processes on a port

`kil :3000` runs `lsof -n -P -t -sTCP:LISTEN -iTCP:3000` and lists only the
processes listening on that TCP port, IPv4 or IPv6. Clients connected to the
port, such as a browser open on a dev server, are not listed, nor are UDP
sockets. Without root, `lsof` does not see other users' processes, so their
ports look free: `kil` then says so and suggests `sudo`. Several ports list
the processes on any of them, and other words are the query, as in
`kil :3000 :5173 node`. `Ctrl-R` looks the ports up again.

### Exit status

| Status | Meaning |
| --- | --- |
| `0` | Every chosen process was signalled |
| `1` | Nothing was chosen, some process was skipped or failed, or listing processes or opening the terminal failed |
| `2` | Usage error |
| `130` | Quit with `Esc` / `Ctrl-C` |
| `128`+n | Ended by signal n while picking, as `143` for `SIGTERM`; the terminal is restored first |

## Notes

- The default signal is `SIGKILL` (`kill -9`), which ends processes without
  giving them a chance to clean up. Use `kil -s TERM` for a graceful shutdown.
- `kil` hides only itself and the `ps` it runs. The shell you started it from
  stays in the list.
- The PID and USER columns stay on screen. When a match is past the right
  edge, the command line after them scrolls, with `..` marking the cut.
- Control characters, bidirectional controls, and invalid UTF-8 in command
  lines are shown as `?`, so that a process cannot send escape sequences to
  your terminal.
- Before each signal, `kil` runs `ps` for the PID again and skips the process
  if its user or command line changed or it exited, as when its PID now
  belongs to another process. A process that exits and has its PID reused by
  an identical command line in between cannot be told apart.

## License

[MIT](LICENSE). Matching uses fzf's algorithm, also under the
[MIT License](https://github.com/junegunn/fzf/blob/master/LICENSE).
