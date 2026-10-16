"""Print one line per file, link and directory under a tree (sorted, files with a SHA-1), so the
openk2 tests can check that a run changed nothing or that revert restored everything.
  snap.py ROOT [EXCLUDE_PREFIX ...]   (prefixes are relative, like ./mnt/UDISK/openk2/log)"""
import hashlib, os, sys

root, excl = sys.argv[1], sys.argv[2:]
out = []
for d, dirs, files in os.walk(root):
    for n in dirs + files:
        p = os.path.join(d, n)
        rel = "./" + os.path.relpath(p, root)
        if any(rel == e or rel.startswith(e + "/") for e in excl):
            continue
        if os.path.islink(p):
            out.append("L %s -> %s" % (rel, os.readlink(p)))
        elif os.path.isfile(p):
            with open(p, "rb") as f:
                out.append("F %s %s %o" % (rel, hashlib.sha1(f.read()).hexdigest(), os.stat(p).st_mode & 0o777))
        else:
            out.append("D %s" % rel)
print("\n".join(sorted(out)))
