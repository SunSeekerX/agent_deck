"""WSL directory operations. Input paths are argv data, never shell source."""
import ctypes
import os
import re
import select
import signal
import stat
import sys


def in_targets(value, targets):
    return any(value == t or value.startswith(t + b"/") for t in targets)


def proc_match(pid, targets):
    proc = b"/proc/%d/" % pid
    if in_targets(os.readlink(proc + b"cwd"), targets):
        return b"cwd"
    for name in os.listdir(proc + b"fd"):
        try:
            value = os.readlink(proc + b"fd/" + name)
        except FileNotFoundError:
            continue
        if in_targets(value, targets):
            return b"handle"
    with open(proc + b"maps", "rb") as maps:
        for line in maps:
            fields = line.rstrip(b"\n").split(None, 5)
            if len(fields) == 6 and in_targets(fields[5].replace(b"\\012", b"\n"), targets):
                return b"module"
    return None


def proc_stat(pid):
    with open("/proc/%d/stat" % pid, "rb") as f:
        return f.read().rstrip(b"\n")


def scan(targets):
    limited = False
    for name in os.listdir("/proc"):
        if not name.isdecimal():
            continue
        pid = int(name)
        if pid <= 1 or pid == os.getpid():
            continue
        try:
            record = proc_stat(pid)
            match = proc_match(pid, targets)
            if match:
                sys.stdout.buffer.write(b"\0".join([b"M", name.encode(), match, record, b""]))
        except (FileNotFoundError, ProcessLookupError):
            continue
        except OSError:
            limited = True
    sys.stdout.buffer.write(b"I\0" + (b"1" if limited else b"0") + b"\0\0\0")


def release(pid, start, targets):
    if pid <= 1 or start <= 0 or not targets:
        sys.exit(72)
    fd = os.pidfd_open(pid)
    poll = select.poll()
    poll.register(fd, select.POLLIN)
    for sig, timeout in ((signal.SIGTERM, 800), (signal.SIGKILL, 900)):
        if poll.poll(0):
            return
        if int(proc_stat(pid).rsplit(b") ", 1)[1].split()[19]) != start:
            sys.exit(72)
        if not proc_match(pid, targets):
            return
        signal.pidfd_send_signal(fd, sig)
        if poll.poll(timeout):
            return
    sys.exit(75)


def mount_id(fd):
    with open("/proc/self/fdinfo/%d" % fd, "rb") as info:
        for line in info:
            if line.startswith(b"mnt_id:"):
                return int(line.split()[1])
    sys.exit(71)


def identity(st):
    return "%d:%d" % (st.st_dev, st.st_ino)


def check_parent(fd, name):
    if not os.access(".", os.W_OK | os.X_OK, dir_fd=fd):
        raise PermissionError(os.readlink("/proc/self/fd/%d" % fd))
    owner = os.fstat(fd)
    if owner.st_mode & stat.S_ISVTX and os.geteuid() not in (0, owner.st_uid, os.stat(name, dir_fd=fd, follow_symlinks=False).st_uid):
        raise PermissionError(name)


def check_entry(parent, name, expected, mount, purge):
    check_parent(parent, name)
    st = os.stat(name, dir_fd=parent, follow_symlinks=False)
    if identity(st) != expected:
        sys.exit(72)
    if stat.S_ISDIR(st.st_mode):
        fd = os.open(name, os.O_DIRECTORY | os.O_NOFOLLOW | os.O_RDONLY, dir_fd=parent)
        try:
            if identity(os.fstat(fd)) != expected or mount_id(fd) != mount:
                sys.exit(71)
            for child in os.listdir(fd):
                info = os.stat(child, dir_fd=fd, follow_symlinks=False)
                check_entry(fd, child, identity(info), mount, purge)
        finally:
            os.close(fd)
    if purge:
        if identity(os.stat(name, dir_fd=parent, follow_symlinks=False)) != expected:
            sys.exit(72)
        if stat.S_ISDIR(st.st_mode):
            os.rmdir(name, dir_fd=parent)
        else:
            os.unlink(name, dir_fd=parent)


def file_action(op, target, args):
    if not target.startswith("/") or target.startswith("//") or os.path.normpath(target) != target or target == "/":
        sys.exit(71)
    # Paths below a bind mount may alias a protected tree. Never cross a mounted subtree.
    drive = "-"
    with open("/proc/self/mountinfo", "rb") as info:
        for line in info:
            item = line.split()
            mounted = re.sub(rb"\\([0-7]{3})", lambda m: bytes([int(m[1], 8)]), item[4])
            src = os.fsencode(target)
            if re.fullmatch(rb"/mnt/[a-zA-Z]", mounted) and in_targets(src, [mounted]):
                fs, source = item[item.index(b"-") + 1:][:2]
                if fs in (b"9p", b"drvfs") and source.lower() == mounted[-1:].lower()+b":\\134":
                    drive = chr(mounted[-1])
            if in_targets(mounted, [src]) or (item[3] != b"/" and in_targets(src, [mounted])):
                sys.exit(71)
    home = os.path.normpath(os.path.expanduser("~"))
    if home == target or home.startswith(target + "/"):
        sys.exit(71)
    parent, name = os.path.split(target)
    fd = os.open("/", os.O_PATH | os.O_DIRECTORY)
    for part in parent.split("/"):
        if part:
            nxt = os.open(part, os.O_PATH | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=fd)
            os.close(fd)
            fd = nxt
    st = os.stat(name, dir_fd=fd, follow_symlinks=False)
    if stat.S_ISLNK(st.st_mode):
        sys.exit(73)
    if not stat.S_ISDIR(st.st_mode) and not stat.S_ISREG(st.st_mode):
        sys.exit(71)
    if op == "identity":
        print("dir" if stat.S_ISDIR(st.st_mode) else "file", identity(st), drive)
        return
    expected = args[0]
    if identity(st) != expected:
        sys.exit(72)
    if op == "rename":
        dst = args[1]
        if not dst or dst in (".", "..") or "/" in dst:
            sys.exit(71)
        libc = ctypes.CDLL(None, use_errno=True)
        if libc.renameat2(fd, os.fsencode(name), fd, os.fsencode(dst), 1) != 0:
            err = ctypes.get_errno()
            raise OSError(err, os.strerror(err), target)
        return
    if op not in ("check", "purge"):
        sys.exit(71)
    if op == "purge" and not re.fullmatch(r"\.agentdeck_del_[a-f0-9]{32}", name):
        sys.exit(71)
    check_entry(fd, name, expected, mount_id(fd), op == "purge")


try:
    op, *args = sys.argv[1:]
    if op == "scan":
        scan([os.fsencode(s) for s in args])
    elif op == "release":
        release(int(args[0]), int(args[1]), [os.fsencode(s) for s in args[2:]])
    else:
        file_action(op, args[0], args[1:])
except (FileNotFoundError, ProcessLookupError) as err:
    if op != "release":
        print(err, file=sys.stderr)
        sys.exit(72)
except (OSError, AttributeError, ValueError) as err:
    print(err, file=sys.stderr)
    sys.exit(1)
