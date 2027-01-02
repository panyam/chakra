#!/usr/bin/env python3
"""Runs one shell command in each Go module, several at a time.

    each_module.py <label> <jobs> <command> <module>...

make test, make test-examples and make vet call it. The command runs in the
module's folder, with the module's path in $m. With one job, the output streams
and the run stops at the first failure. With more, each module's output prints
when it finishes, every module runs, and the failures are listed at the end.

CI_SLOTS=N also limits the whole machine to N modules at a time, across every
checkout, because local CI runs several branches at once and the timing tests
fail on an overloaded machine. A slot is a locked file, and the kernel drops the
lock when this process exits, however it exits.

SHARD=i/n runs one shard of the packages (shard.py). The command then gets the
module's packages in $pkgs, and a module with none in this shard is skipped.
"""
import fcntl
import os
import signal
import subprocess
import sys
import tempfile
import threading
import time
from concurrent.futures import ThreadPoolExecutor

import shard


def slot_dir():
    cache = os.environ.get("XDG_CACHE_HOME") or os.path.expanduser("~/.cache")
    return os.environ.get("CI_SLOT_DIR") or os.path.join(cache, "chakra", "ci-slots")


def take_slot(slots):
    """Waits for a free slot and returns its locked file. Closing it frees the slot."""
    folder = slot_dir()
    os.makedirs(folder, exist_ok=True)
    while True:
        for i in range(slots):
            f = open(os.path.join(folder, str(i)), "a")
            try:
                fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
                return f
            except BlockingIOError:
                f.close()
        time.sleep(0.2)


def child_env(module, pkgs):
    # A test can run make or this script itself. It must not inherit this run's
    # jobs, or wait for a slot while its own module holds one.
    drop = {"MAKEFLAGS", "MFLAGS", "MAKEOVERRIDES", "CI_SLOTS", "SHARD"}
    env = {k: v for k, v in os.environ.items() if k not in drop}
    env["m"] = module
    if pkgs:
        env["pkgs"] = " ".join("./" + os.path.relpath(p, module) for p in pkgs)
    return env


def main():
    label, jobs, command, modules = sys.argv[1], int(sys.argv[2]), sys.argv[3], sys.argv[4:]
    slots = int(os.environ.get("CI_SLOTS") or 0)
    pkgs = {}
    if os.environ.get("SHARD"):
        pkgs = shard.split(os.environ["SHARD"], modules)
        modules = list(pkgs)

    if jobs <= 1:
        for module in modules:
            slot = take_slot(slots) if slots else None
            print(f"==> {label} {module}", flush=True)
            code = subprocess.call(["sh", "-c", command], cwd=module, env=child_env(module, pkgs.get(module)))
            if slot:
                slot.close()
            if code:
                return 1
        return 0

    lock = threading.Lock()
    running, failed = set(), []

    def stop(signum, _frame):
        for p in list(running):
            p.terminate()
        os._exit(128 + signum)

    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)

    def run(module):
        slot = take_slot(slots) if slots else None
        try:
            start = time.monotonic()
            with tempfile.TemporaryFile() as out:
                p = subprocess.Popen(["sh", "-c", command], cwd=module,
                                     env=child_env(module, pkgs.get(module)),
                                     stdout=out, stderr=subprocess.STDOUT)
                running.add(p)
                code = p.wait()
                running.discard(p)
                out.seek(0)
                with lock:
                    print(f"==> {label} {module} ({time.monotonic() - start:.0f}s)", flush=True)
                    while chunk := out.read(1 << 20):
                        sys.stdout.buffer.write(chunk)
                    sys.stdout.buffer.flush()
                    if code:
                        failed.append(module)
        finally:
            if slot:
                slot.close()

    with ThreadPoolExecutor(jobs) as pool:
        for f in [pool.submit(run, m) for m in modules]:
            f.result()
    if failed:
        print(f"==> {label} failed in: {' '.join(sorted(failed))}", flush=True)
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
