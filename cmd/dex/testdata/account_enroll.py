"""Drive local dex enrollment through a private, in-memory terminal."""
import os
import pty
import re
import select
import signal
import sys
import time

executable, data, confirmation = sys.argv[1:]
pid, terminal = pty.fork()
if pid == 0:
    os.execv(executable, (executable, "account", "enroll", "--data-dir", data))

transcript = bytearray()
confirmed = False
deadline = time.monotonic() + 20
status = None
try:
    while (remaining := deadline - time.monotonic()) > 0:
        if not select.select([terminal], [], [], remaining)[0]:
            break
        try:
            chunk = os.read(terminal, 4096)
        except OSError:
            break
        if not chunk:
            break
        transcript.extend(chunk)
        if not confirmed and b"Type saved to enroll: " in transcript:
            os.write(terminal, confirmation.encode() + b"\n")
            confirmed = True
    if time.monotonic() >= deadline:
        raise TimeoutError("Dex enrollment did not finish")
    _, status = os.waitpid(pid, 0)
finally:
    os.close(terminal)
    if status is None:
        os.kill(pid, signal.SIGKILL)
        os.waitpid(pid, 0)

if confirmation != "saved":
    if os.waitstatus_to_exitcode(status) == 0 or b"Account access token:" in transcript:
        sys.exit("Dex did not cancel enrollment")
else:
    value = re.search(rb"Account access token: ([A-Z0-9]+)\r?\n", transcript)
    if not value or os.waitstatus_to_exitcode(status) != 0:
        sys.exit("Dex did not enroll through the terminal")
    # The Go caller reads this pipe. The terminal transcript stays private.
    sys.stdout.buffer.write(value.group(1))
