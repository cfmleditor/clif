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


def compare(name, root, before, after):
    old, strict_old = findings(before, root)
    new, strict_new = findings(after, root)
    added = (new - old) | (strict_new - strict_old)
    print(f"{name}: unresolved {old.total()} -> {new.total()}, "
          f"strict {strict_old.total()} -> {strict_new.total()}, "
          f"indexed {before['indexed']} -> {after['indexed']}")
    for (file, line, caller, receiver, method), count in sorted(added.items()):
        print(f"  +{count} {file}:{line} {caller} {receiver}.{method}")
    return bool(added) or after["indexed"] < before["indexed"]


def scan(binary, paths):
    return json.loads(subprocess.check_output(
        [binary, "unresolved", "--json", "--confidence", *paths]))


def run(before, after):
    here = Path(__file__).resolve().parent
    projects = json.loads((here / "projects.json").read_text())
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
            failed |= compare(name, root, scan(before, paths), scan(after, paths))
    return failed


if __name__ == "__main__":
    sys.exit(run(*sys.argv[1:]))
