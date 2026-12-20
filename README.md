# kil

An fzf-like process killer: find processes interactively and kill them.

```sh
kil <query>
kil :<port>
```

Selected processes stay on screen when the query changes, so you can select
across several queries. fzf itself is not needed.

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
kil :3000 :5173 node   # processes on either port that match "node"
kil -- -zsh            # use -- when the query starts with "-"
kil --help             # show usage
kil -v                 # show the version (also --version)
```

`kil` hides only itself and the `ps` it runs: the shell you started it from
stays in the list, so `kil zsh` can kill that shell.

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

The query is edited with readline's keys:

| Key | Action |
| --- | --- |
| `Ctrl-A` / `Home` | Move to the start of the query |
| `Ctrl-E` / `End` | Move to the end of the query |
| `Ctrl-B` / `Left` | Move one character left |
| `Ctrl-F` / `Right` | Move one character right |
| `Backspace` | Delete the character before the cursor |
| `Ctrl-D` / `Delete` | Delete the character under the cursor |
| `Ctrl-U` | Delete to the start of the query |
| `Ctrl-K` | Delete to the end of the query |
| `Ctrl-W` | Delete the word before the cursor |

Each process is reported as `sent SIGKILL:` (or the signal chosen) on stdout,
or as `skipped:` or `failed:` with the reason on stderr.

## License

[MIT](LICENSE). Matching uses fzf's algorithm, also under the
[MIT License](https://github.com/junegunn/fzf/blob/master/LICENSE).
