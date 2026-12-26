import base64
import ctypes
import errno
import hashlib
import json
import os
import selectors
import shutil
import signal
import stat
import struct
import subprocess
import sys
import time

CHUNK = 24 * 1024


def read_frame(fd, offset, length):
    if offset < 0 or not 0 <= length <= CHUNK:
        raise ValueError("invalid range")
    return frame(os.pread(fd, length, offset), offset)


def frame(data, offset):
    return {
        "offset": offset,
        "length": len(data),
        "sha256": hashlib.sha256(data).hexdigest(),
        "data": base64.b64encode(data).decode("ascii"),
    }


def metadata(info):
    mode = info.st_mode
    kind = "other"
    if stat.S_ISREG(mode):
        kind = "file"
    elif stat.S_ISDIR(mode):
        kind = "directory"
    elif stat.S_ISLNK(mode):
        kind = "symlink"
    return {"kind": kind, "size": info.st_size, "mtimeMs": info.st_mtime_ns // 1_000_000,
            "identity": f"{info.st_dev}:{info.st_ino}:{info.st_ctime_ns}"}


def open_regular(target, root, nofollow):
    flags = os.O_RDONLY | os.O_NONBLOCK
    if nofollow:
        flags |= os.O_NOFOLLOW
    if not root:
        fd = os.open(target, flags)
    else:
        # Resolve the directory first. Open the resolved path without following
        # links so a concurrent rename cannot redirect the open outside root.
        root = os.path.realpath(root, strict=True)
        parent = os.path.realpath(os.path.dirname(target), strict=True)
        if os.path.commonpath([root, parent]) != root:
            raise OSError(errno.EXDEV, "outside workspace")
        directory = os.open("/", os.O_RDONLY | os.O_DIRECTORY)
        try:
            for component in parent.split("/")[1:]:
                if component:
                    nested = os.open(
                        component, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=directory
                    )
                    os.close(directory)
                    directory = nested
            fd = os.open(os.path.basename(target), flags, dir_fd=directory)
        finally:
            os.close(directory)
    if not stat.S_ISREG(os.fstat(fd).st_mode):
        os.close(fd)
        raise OSError(errno.EINVAL, "expected regular file")
    return fd


def put_status(directory, status):
    pending = os.path.join(directory, "pending")
    with open(pending, "x", encoding="utf-8") as file:
        json.dump(status, file)
    os.replace(pending, os.path.join(directory, "status"))


def enable_subreaper():
    if ctypes.CDLL(None, use_errno=True).prctl(36, 1, 0, 0, 0) != 0:
        raise OSError(ctypes.get_errno(), "cannot supervise command")


def run(args):
    directory = args["dir"]
    os.umask(0o077)
    os.mkdir(directory, 0o700)
    # Linux reparents orphaned descendants to this supervisor. The leader
    # stays unreaped until after the last signal, which pins the group ID.
    enable_subreaper()
    with (
        open(os.path.join(directory, "output"), "xb", buffering=0) as output,
        selectors.DefaultSelector() as pipes,
    ):
        child_env = json.loads(os.environ.pop("DEX_BEAM_CHILD_ENV"))
        env = os.environ.copy() if args["inherit"] else {}
        env.update(child_env)
        try:
            child = subprocess.Popen(
                args["argv"], cwd=args["cwd"], env=env, stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True,
            )
        except (OSError, ValueError):
            put_status(directory, {"confirmed": True, "spawnError": True, "size": 0})
            return
        pipes.register(child.stdout, selectors.EVENT_READ, 0)
        pipes.register(child.stderr, selectors.EVENT_READ, 1)
        killed = False
        deadline = None
        if args["timeout"] > 0:
            deadline = time.monotonic() + args["timeout"]
        drain_until = None
        canceled = False
        timed_out = False
        def kill_group():
            try:
                os.killpg(child.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass

        def reap_descendants():
            # The direct children include any descendants that Linux reparents
            # here. Their PIDs cannot be reused until this supervisor reaps them.
            with open(f"/proc/self/task/{os.getpid()}/children", encoding="ascii") as file:
                for pid in map(int, file.read().split()):
                    try:
                        os.kill(pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass
            while True:
                try:
                    pid, _ = os.waitpid(-1, os.WNOHANG)
                except ChildProcessError:
                    return True
                if pid == 0:
                    return False

        output_error = False
        confirmed = False
        exit_code = None
        while True:
            if not killed:
                canceled = os.path.exists(os.path.join(directory, "cancel"))
                timed_out = deadline is not None and time.monotonic() >= deadline
                exited = os.waitid(os.P_PID, child.pid, os.WEXITED | os.WNOHANG | os.WNOWAIT)
                if canceled or timed_out or exited is not None or output_error:
                    kill_group()
                    killed = True
                    drain_until = time.monotonic() + 3
            if killed:
                exit_code = child.poll()
                confirmed = exit_code is not None and reap_descendants()
                if (confirmed and (not pipes.get_map() or output_error)) or time.monotonic() >= drain_until:
                    break
            if output_error or not pipes.get_map():
                time.sleep(0.02)
                continue
            try:
                for key, _ in pipes.select(0.05):
                    data = os.read(key.fd, CHUNK)
                    if data:
                        record = struct.pack("!BI", key.data, len(data)) + data
                        if output.write(record) != len(record):
                            raise OSError(errno.EIO, "short output write")
                    else:
                        pipes.unregister(key.fileobj)
            except OSError:
                output_error = True
        put_status(directory, {
            "confirmed": confirmed, "canceled": canceled, "timedOut": timed_out,
            "exitCode": exit_code, "size": output.tell(),
            "outputError": output_error or bool(pipes.get_map()),
        })


def write_operation(op, args):
    temp = args["temp"]
    if op == "write-start":
        os.makedirs(os.path.dirname(temp), exist_ok=True)
        with open(temp, "xb", opener=lambda path, flags: os.open(path, flags, 0o600)):
            pass
    elif op == "write-abort":
        try:
            os.unlink(temp)
        except FileNotFoundError:
            pass
    else:
        fd = os.open(temp, os.O_WRONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        try:
            info = os.fstat(fd)
            if not stat.S_ISREG(info.st_mode):
                raise ValueError("invalid write target")
            if op == "write-chunk":
                data = base64.b64decode(os.environ["DEX_BEAM_FILE_DATA"], validate=True)
                if not 0 < len(data) <= CHUNK or info.st_size != args["offset"]:
                    raise ValueError("invalid write range")
                if os.pwrite(fd, data, args["offset"]) != len(data):
                    raise OSError(errno.EIO, "short file write")
            elif op == "write-commit":
                if info.st_size != args["size"]:
                    raise ValueError("incomplete file")
                os.fchmod(fd, 0o644)
                os.replace(temp, args["path"])
            else:
                raise ValueError("unknown write operation")
        finally:
            os.close(fd)
    return {}


def spill_output(args):
    target = args["path"]
    temp = os.path.join(args["dir"], "spill")
    with open(os.path.join(args["dir"], "output"), "rb") as spool:
        try:
            with open(temp, "xb", opener=lambda path, flags: os.open(path, flags, 0o600)) as output:
                remaining = args["size"]
                while remaining > 0:
                    header = spool.read(5)
                    if len(header) != 5:
                        raise ValueError("incomplete output record")
                    stream, size = struct.unpack("!BI", header)
                    if stream > 1 or not 0 < size <= CHUNK or size + 5 > remaining:
                        raise ValueError("invalid output record")
                    data = spool.read(size)
                    if len(data) != size:
                        raise ValueError("incomplete output record")
                    output.write(data)
                    remaining -= size + 5
                if spool.read(1):
                    raise ValueError("unexpected output")
            os.replace(temp, target)
        finally:
            if os.path.exists(temp):
                os.unlink(temp)
    return {}


def execute(op, args):
    if op == "run":
        run(args)
        return {}
    if op == "poll":
        directory = args["dir"]
        reply = {}
        try:
            with open(os.path.join(directory, "status"), encoding="utf-8") as file:
                reply["status"] = json.load(file)
        except FileNotFoundError:
            pass
        fd = open_regular(os.path.join(directory, "output"), "", True)
        try:
            reply["frame"] = read_frame(fd, args["offset"], CHUNK)
        finally:
            os.close(fd)
        return reply
    if op == "cancel":
        fd = os.open(os.path.join(args["dir"], "cancel"), os.O_WRONLY | os.O_CREAT | os.O_NOFOLLOW | os.O_NONBLOCK, 0o600)
        os.close(fd)
        return {}
    if op == "clean":
        shutil.rmtree(args["dir"])
        return {}
    if op == "spill":
        return spill_output(args)
    if op.startswith("write-"):
        return write_operation(op, args)
    target = args.get("path", "")
    if op == "home":
        enable_subreaper()
        with open(f"/proc/self/task/{os.getpid()}/children", encoding="ascii") as file:
            file.read()
        return {"path": os.path.expanduser("~"), "arch": os.uname().machine}
    if op == "check-frame":
        return frame(bytes(CHUNK), 0)
    if op == "canonical":
        return {"path": os.path.realpath(target, strict=True)}
    if op == "stat":
        return metadata(os.lstat(target))
    if op == "list":
        with os.scandir(target) as entries:
            return {"entries": [
                dict(metadata(entry.stat(follow_symlinks=False)), name=entry.name) for entry in entries
            ]}
    if op == "mkdir":
        if args["recursive"]:
            os.makedirs(target, exist_ok=True)
        else:
            os.mkdir(target)
        return {}
    if op == "remove":
        info = os.lstat(target)
        if stat.S_ISDIR(info.st_mode):
            if args["recursive"]:
                shutil.rmtree(target)
            else:
                os.rmdir(target)
        else:
            os.unlink(target)
        return {}
    if op == "read":
        fd = open_regular(target, args.get("root", ""), args.get("noFollow", False))
        try:
            info = metadata(os.fstat(fd))
            if args.get("identity", info["identity"]) != info["identity"]:
                raise OSError(errno.ESTALE, "file changed during reading")
            if "maxBytes" in args and info["size"] > args["maxBytes"]:
                raise OSError(errno.EFBIG, "file exceeds the limit")
            return {"info": info, "frame": read_frame(fd, args["offset"], args["length"])}
        finally:
            os.close(fd)
    raise ValueError("unknown operation")


try:
    result = execute(sys.argv[1], json.loads(sys.argv[2]))
    print(json.dumps(result, separators=(",", ":")))
except OSError as exc:
    print(json.dumps({"errno": errno.errorcode.get(exc.errno, "EIO")}))
except (ValueError, TypeError):
    print(json.dumps({"errno": "EINVAL"}))
