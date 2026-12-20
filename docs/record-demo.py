"""Record docs/demo.gif.

Run from the repository root on Linux, with Go and agg installed:

    python3 docs/record-demo.py

kil runs in a new PID namespace with only the demo processes below, so the
GIF shows none of the user's own processes. The keys are typed into a pty
and the screen is saved as an asciicast, which agg turns into a GIF.
"""

import fcntl
import json
import os
import pty
import select
import struct
import subprocess
import tempfile
import termios
import time

COLS, ROWS = 72, 10

PROCS = [
    "node dev-server.js --port 3000",
    "node worker.js --queue mail",
    "python3 manage.py runserver",
    "python3 train.py --epochs 50",
    "postgres -D /var/lib/postgresql/data",
    "redis-server *:6379",
]

# (seconds to wait, keys to type next)
STEPS = [(1.5, b"")]
STEPS += [(0.15, bytes([c])) for c in b"node"]
STEPS += [(1.0, b"\x1ba"), (1.2, b"\x15")]  # Alt-A, Ctrl-U
STEPS += [(0.15, bytes([c])) for c in b"python"]
STEPS += [(1.2, b"\t"), (1.5, b"\r"), (2.5, b"")]


def record(kil, fifo):
    # Each demo process is a cat blocked on a fifo, renamed with exec -a,
    # so that ps shows the demo command line and nothing after it.
    setup = f"exec 3<>{fifo}; "
    setup += " ".join(f"(exec -a {json.dumps(p)} cat <&3) &" for p in PROCS)
    setup += f" sleep 0.3; exec {kil}"

    pid, fd = pty.fork()
    if pid == 0:
        os.environ["TERM"] = "xterm-256color"
        os.execvp("unshare", ["unshare", "--user", "--map-current-user",
                              "--pid", "--fork", "--mount-proc",
                              "bash", "-c", setup])
    fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", ROWS, COLS, 0, 0))

    events, start = [], time.time()

    def read_for(seconds):
        end = time.time() + seconds
        while (left := end - time.time()) > 0:
            if not select.select([fd], [], [], left)[0]:
                continue
            try:
                data = os.read(fd, 65536)
            except OSError:  # the pty is closed once kil exits
                return
            events.append([round(time.time() - start, 3), "o",
                           data.decode("utf-8", "replace")])

    for wait, keys in STEPS:
        read_for(wait)
        if keys:
            os.write(fd, keys)
    read_for(0.5)
    os.waitpid(pid, 0)
    return events


def main():
    with tempfile.TemporaryDirectory() as tmp:
        kil = os.path.join(tmp, "kil")
        subprocess.run(["go", "build", "-o", kil, "."], check=True)
        fifo = os.path.join(tmp, "fifo")
        os.mkfifo(fifo)
        events = record(kil, fifo)

        cast = os.path.join(tmp, "demo.cast")
        with open(cast, "w") as f:
            f.write(json.dumps({"version": 2, "width": COLS, "height": ROWS}))
            f.write("\n")
            for e in events:
                f.write(json.dumps(e) + "\n")
        subprocess.run(["agg", "--font-size", "16", cast, "docs/demo.gif"],
                       check=True)


main()
