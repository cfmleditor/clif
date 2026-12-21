"""Compare individual findings from two clif binaries on pinned CFML projects."""
import json
import subprocess
import sys
from collections import Counter
from pathlib import Path
from tempfile import TemporaryDirectory


def findings(report, root):
    def key(call):
        return (str(Path(call["file"]).relative_to(root)), call["line"],
                call.get("caller", ""), call.get("variable", ""), call["function"])

    unresolved = Counter(key(c) for c in report["calls"])
    strict = unresolved + Counter(key(c) for c in report.get("inferredCalls") or [])
    return unresolved, strict


ACCEPTED = "accepted-additions.txt"


def accepted_additions(here):
    """The findings a PR may add, each `project<TAB>file:line<TAB>caller<TAB>receiver.method`
    (the key compare prints, tab-separated), read from the tree being compared.

    The file is part of the PR's own diff, so an entry is reviewed where a new
    finding is: a line in it accepts that one finding and nothing else. A
    line whose finding no longer appears is reported, not failed, so it can
    be cleared at leisure.
    """
    path = here / ACCEPTED
    if not path.exists():
        return set()

    out = set()
    for raw in path.read_text().splitlines():
        line = raw.split("#", 1)[0].rstrip(" \t\r\n")
        if not line.strip():
            continue
        fields = line.split("\t")
        if len(fields) != 4:
            raise SystemExit(f"{path}: want 4 tab-separated fields, got {line!r}")
        out.add(tuple(fields))
    return out


def compare(name, root, before, after, accepted):
    old, strict_old = findings(before, root)
    new, strict_new = findings(after, root)
    added = (new - old) | (strict_new - strict_old)
    print(f"{name}: unresolved {old.total()} -> {new.total()}, "
          f"strict {strict_old.total()} -> {strict_new.total()}, "
          f"indexed {before['indexed']} -> {after['indexed']}")
    unaccepted = 0
    for (file, line, caller, receiver, method), count in sorted(added.items()):
        key = (name, f"{file}:{line}", caller, f"{receiver}.{method}")
        if key in accepted:
            print(f"  accepted +{count} {file}:{line} {caller} {receiver}.{method}")
            continue
        unaccepted += 1
        print(f"  +{count} {file}:{line} {caller} {receiver}.{method}")
    for entry in sorted(accepted):
        if entry[0] == name and not any(
            (name, f"{f}:{l}", c, f"{r}.{m}") == entry
            for (f, l, c, r, m) in added
        ):
            print(f"  note: accepted addition not found, clear it: {'  '.join(entry[1:])}")
    return unaccepted > 0 or after["indexed"] < before["indexed"]


def scan(binary, paths):
    return json.loads(subprocess.check_output(
        [binary, "unresolved", "--json", "--confidence", *paths]))


def run(before, after):
    here = Path(__file__).resolve().parent
    projects = json.loads((here / "projects.json").read_text())
    accepted = accepted_additions(here)
    failed = False
    for name, (repo, sha, frameworks) in projects.items():
        with TemporaryDirectory() as tmp:
            # The root basename participates in CFML component path matching.
            root = Path(tmp) / name
            root.mkdir()
            subprocess.run(["git", "init", "-q"], cwd=root, check=True)
            subprocess.run(["git", "fetch", "-q", "--depth=1",
                            f"https://github.com/{repo}.git", sha], cwd=root, check=True)
            subprocess.run(["git", "checkout", "-q", "--detach", sha], cwd=root, check=True)
            if frameworks is not None:
                config = ((here / "masacms.json").read_text() if name == "masa"
                          else json.dumps({"frameworks": frameworks}))
                (root / ".clif.json").write_text(config)
            paths = [root]
            if name == "wheels":
                paths.append(root / "vendor/wheels")
            failed |= compare(name, root, scan(before, paths), scan(after, paths), accepted)
    return failed


if __name__ == "__main__":
    sys.exit(run(*sys.argv[1:]))
