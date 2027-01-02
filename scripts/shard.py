#!/usr/bin/env python3
"""Splits the packages of some Go modules into shards that take about as long as each other.

    shard.py <i>/<n> <module>...

It prints shard i's packages, one per line, such as examples/agents/codeq. Each
package is in exactly one shard. The slowest goes first, into the shard with the
least work so far, so every machine makes the same split from the same tree.
each_module.py calls split when SHARD is set.

shard_weights.txt has the seconds each slow package takes. A package it doesn't
list counts as 2 seconds, so a new package needs no edit here.
"""
import os
import re
import subprocess
import sys

DEFAULT_SECONDS = 2


def parse(shard):
    """Returns i and n from "i/n", and exits when they don't make sense."""
    m = re.fullmatch(r"(\d+)/(\d+)", shard)
    if not m or not 1 <= int(m[1]) <= int(m[2]):
        sys.exit(f"SHARD is {shard!r}, want i/n with i from 1 to n, such as 2/4")
    return int(m[1]), int(m[2])


def weights():
    out = {}
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "shard_weights.txt")) as f:
        for line in f:
            line = line.split("#")[0].split()
            if line:
                out[line[1]] = int(line[0])
    return out


def packages(module):
    """Lists the module's packages as paths from the repo's root."""
    out = subprocess.run(["go", "list", "-f", "{{.Dir}}", "./..."], cwd=module, check=True,
                         capture_output=True, text=True).stdout
    root = os.path.realpath(".")
    return [os.path.relpath(os.path.realpath(d), root) for d in out.splitlines()]


def assign(seconds, n):
    """Splits {package: seconds} into n lists."""
    shards, load = [[] for _ in range(n)], [0] * n
    for p in sorted(seconds, key=lambda p: (-seconds[p], p)):
        i = load.index(min(load))
        shards[i].append(p)
        load[i] += seconds[p]
    return shards


def split(shard, modules):
    """Returns {module: [its packages in this shard]}, without the modules that have none."""
    i, n = parse(shard)
    known = weights()
    module_of = {p: m for m in modules for p in packages(m)}
    mine = assign({p: known.get(p, DEFAULT_SECONDS) for p in module_of}, n)[i - 1]
    out = {}
    for m in modules:
        ps = sorted(p for p in mine if module_of[p] == m)
        if ps:
            out[m] = ps
    return out


if __name__ == "__main__":
    for ps in split(sys.argv[1], sys.argv[2:]).values():
        print("\n".join(ps))
