"""Judge the language server's inline completion and Go to Declaration
against the pinned CFML projects, by what each project's code itself does.

    python3 scripts/corpus/lsp_check.py <clif> [--corpus DIR] [--max-files N] [--json DIR] [project ...]

For each project in projects.json (or those named), the server is started over
stdio on a checkout, fetched at its pinned commit as compare.py fetches it, or
taken from DIR/<project> with --corpus. Then, in each file (a random sample of
--max-files, 1,500 by default, fixed by seed):

- At up to 25 call sites, the call's arguments are deleted and inline
  completion is asked for after its `(`. A suggestion is contradicted when
  the call as written passes fewer positional arguments than it fills in, or
  names its arguments and leaves out one it fills in. Calls passing
  argumentCollection are not judged.
- At each `x = new path.To.Thing(` line, the line is cut after `new ` and the
  suggestion compared with the component written there.
- At each `<cfinvoke ... method="m"`, the line is cut after the method and
  each suggested argument looked for in the tag's attributes and its
  <cfinvokeargument> children.
- On each method name in a .cfc, Go to Declaration is asked for, and each
  answer's line checked to name the method.

A contradicted suggestion is either a wrong resolution or code that does not
pass what its callee requires; the report lists them for a person to judge.
Nothing here fails a build: it measures, as `make resolution-report` does.
"""
import argparse
import json
import os
import random
import re
import statistics
import subprocess
import sys
import time
from pathlib import Path
from tempfile import TemporaryDirectory

HERE = Path(__file__).resolve().parent

KEYWORDS = {"if", "for", "while", "switch", "catch", "function", "return", "elseif", "and", "or", "not", "new",
            "var", "in", "case", "try", "else", "do", "throw", "include", "import", "param", "lock", "thread",
            "transaction", "savecontent", "abort", "location", "writeoutput", "component", "interface", "property"}
CALL = re.compile(r"(?<![\w.$#])((?:[A-Za-z_]\w*(?:\(\))?\.)*)([A-Za-z_]\w*)\(")
NEW = re.compile(r"^(\s*(?:<cfset\s+)?(?:var\s+)?([A-Za-z_][\w.]*)\s*=\s*new\s+)([A-Za-z_][\w.]*)\s*\(", re.I)
INVOKE = re.compile(r"<cfinvoke\b[^>]*?\bmethod\s*=\s*([\"'])(\w+)\1", re.I)
FUNC = re.compile(r"(?:\bfunction\s+([A-Za-z_]\w*)\s*\(|<cffunction\b[^>]*?\bname\s*=\s*[\"']([A-Za-z_]\w*)[\"'])", re.I)
NAMED = re.compile(r"^([A-Za-z_]\w*)\s*[=:](?!=)")
SNIPPET_ARG = re.compile(r"\$\{\d+:([^}]*)\}")
ATTR = re.compile(r"\s([\w:-]+)\s*=", re.I)
CHILD = re.compile(r"<cfinvokeargument\b[^>]*?\bname\s*=\s*[\"'](\w+)[\"']", re.I)
SITES_PER_FILE = 25


class Server:
    """A clif language server over stdio."""

    def __init__(self, clif, root):
        self.p = subprocess.Popen([clif], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                  cwd=root)
        self.id = 0
        self.logs = []
        self.versions = {}
        self.request("initialize", {
            "rootUri": uri(root), "workspaceFolders": [{"uri": uri(root), "name": os.path.basename(root)}],
            "capabilities": {"textDocument": {"inlineCompletion": {}}}})
        self.notify("initialized", {})
        while not any("indexing complete" in line for line in self.logs):
            self.handle(self.read())

    def send(self, message):
        body = json.dumps(message).encode()
        self.p.stdin.write(b"Content-Length: %d\r\n\r\n" % len(body) + body)
        self.p.stdin.flush()

    def read(self):
        header = b""
        while not header.endswith(b"\r\n\r\n"):
            c = self.p.stdout.read(1)
            if not c:
                raise EOFError("the server exited")
            header += c
        length = next(int(line.split(b":")[1]) for line in header.split(b"\r\n")
                      if line.lower().startswith(b"content-length"))
        return json.loads(self.p.stdout.read(length))

    def handle(self, message):
        """Answers a request from the server; keeps its log messages."""
        if "id" in message and "method" in message:
            self.send({"jsonrpc": "2.0", "id": message["id"], "result": None})
        elif message.get("method") == "window/logMessage":
            self.logs.append(message["params"]["message"])

    def request(self, method, params):
        self.id += 1
        self.send({"jsonrpc": "2.0", "id": self.id, "method": method, "params": params})
        while True:
            message = self.read()
            if "method" in message:
                self.handle(message)
            elif message.get("id") == self.id:
                return message

    def notify(self, method, params):
        self.send({"jsonrpc": "2.0", "method": method, "params": params})

    def set_text(self, path, text):
        version = self.versions.get(path, 0) + 1
        self.versions[path] = version
        if version == 1:
            self.notify("textDocument/didOpen", {"textDocument": {
                "uri": uri(path), "languageId": "cfml", "version": version, "text": text}})
        else:
            self.notify("textDocument/didChange", {"textDocument": {"uri": uri(path), "version": version},
                                                   "contentChanges": [{"text": text}]})

    def close(self, path):
        self.notify("textDocument/didClose", {"textDocument": {"uri": uri(path)}})
        self.versions.pop(path, None)

    def stop(self):
        self.request("shutdown", None)
        self.notify("exit", None)
        self.p.stdin.close()
        try:
            self.p.wait(timeout=30)
        except subprocess.TimeoutExpired:
            print("  the server did not exit; killed", file=sys.stderr)
            self.p.kill()


def uri(path):
    return "file://" + path


def utf16(s):
    return len(s.encode("utf-16-le")) // 2


def split_args(line, start):
    """The top-level arguments of the call whose `(` ends at start, and the
    index of its `)`; None when the call does not close on the line."""
    depth, cur, args, quote = 0, "", [], None
    i = start
    while i < len(line):
        c = line[i]
        if quote:
            cur += c
            if c == quote:
                if i + 1 < len(line) and line[i + 1] == quote:
                    cur += quote
                    i += 1
                else:
                    quote = None
        elif c in "\"'":
            quote = c
            cur += c
        elif c in "([{":
            depth += 1
            cur += c
        elif c in ")]}":
            if depth == 0:
                if cur.strip():
                    args.append(cur.strip())
                return args, i
            depth -= 1
            cur += c
        elif c == "," and depth == 0:
            args.append(cur.strip())
            cur = ""
        else:
            cur += c
        i += 1
    return None


def replace_line(lines, n, text):
    return "\n".join(lines[:n] + [text] + lines[n + 1:])


def check(clif, root, max_files, seed=1):
    rng = random.Random(seed)
    server = Server(clif, root)
    out = {"inline": [], "new": [], "invoke": [], "decl": [], "latency": [], "errors": []}

    def inline(path, line, char):
        started = time.time()
        r = server.request("textDocument/inlineCompletion", {
            "textDocument": {"uri": uri(path)}, "position": {"line": line, "character": char},
            "context": {"triggerKind": 2}})
        out["latency"].append(time.time() - started)
        if "error" in r:
            out["errors"].append([rel(path), line + 1, r["error"]["message"]])
            return None
        items = r.get("result") or []
        return items[0]["insertText"]["value"] if items else ""

    def rel(path):
        return os.path.relpath(path, root) if path.startswith(root) else path

    files = sorted(str(f) for f in Path(root).rglob("*") if f.suffix.lower() in (".cfc", ".cfm") and f.is_file())
    rng.shuffle(files)

    for path in files[:max_files]:
        text = Path(path).read_text(encoding="utf-8", errors="replace")
        if len(text) > 400_000:
            continue
        lines = text.split("\n")
        sites = []
        for n, line in enumerate(lines):
            if line.lstrip().startswith(("//", "*", "<!---")):
                continue
            for m in CALL.finditer(line):
                if m.group(2).lower() not in KEYWORDS and (args := split_args(line, m.end())):
                    sites.append(("call", n, m, args))
            if m := NEW.match(line):
                sites.append(("new", n, m, None))
            if m := INVOKE.search(line):
                sites.append(("invoke", n, m, None))
        rng.shuffle(sites)

        for kind, n, m, parsed in sites[:SITES_PER_FILE]:
            line = lines[n]
            if kind == "call":
                args, close = parsed
                server.set_text(path, replace_line(lines, n, line[:m.end()] + line[close:]))
                got = inline(path, n, utf16(line[:m.end()]))
                if got is not None:
                    out["inline"].append({
                        "file": rel(path), "line": n + 1, "call": m.group(1) + m.group(2), "args": args,
                        "named": [NAMED.match(a).group(1).lower() for a in args if NAMED.match(a)],
                        "got": got, "suggested": SNIPPET_ARG.findall(got)})
            elif kind == "new":
                server.set_text(path, replace_line(lines, n, m.group(1)))
                got = inline(path, n, utf16(m.group(1)))
                if got is not None:
                    out["new"].append({"file": rel(path), "line": n + 1, "var": m.group(2),
                                       "written": m.group(3), "got": got})
            else:
                server.set_text(path, replace_line(lines, n, line[:m.end()]))
                got = inline(path, n, utf16(line[:m.end()]))
                if got is not None:
                    end = line.find(">", m.start())
                    attrs = {a.lower() for a in ATTR.findall(" " + line[m.start():end if end >= 0 else len(line)])}
                    children = set()
                    for k in range(n + 1, min(n + 40, len(lines))):
                        if re.search(r"</cfinvoke>", lines[k], re.I):
                            break
                        children |= {c.lower() for c in CHILD.findall(lines[k])}
                    out["invoke"].append({"file": rel(path), "line": n + 1, "method": m.group(2),
                                          "passed": sorted(attrs | children), "got": got,
                                          "suggested": re.findall(r"(\w+)=\"\$\{", got)})

        server.set_text(path, text)
        if path.lower().endswith(".cfc"):
            for n, line in enumerate(lines):
                for m in FUNC.finditer(line):
                    name = m.group(1) or m.group(2)
                    col = m.start(1) if m.group(1) else m.start(2)
                    started = time.time()
                    r = server.request("textDocument/declaration", {
                        "textDocument": {"uri": uri(path)},
                        "position": {"line": n, "character": utf16(line[:col]) + 1}})
                    out["latency"].append(time.time() - started)
                    if "error" in r:
                        out["errors"].append([rel(path), n + 1, r["error"]["message"]])
                        continue
                    locations = r.get("result") or []
                    if isinstance(locations, dict):
                        locations = [locations]
                    answers = []
                    for loc in locations:
                        target = loc.get("uri", loc.get("targetUri", ""))[len("file://"):]
                        at = (loc.get("range") or loc.get("targetSelectionRange"))["start"]["line"]
                        try:
                            target_line = Path(target).read_text(encoding="utf-8", errors="replace").split("\n")[at]
                        except (OSError, IndexError):
                            target_line = ""
                        answers.append({"file": rel(target), "line": at + 1, "text": target_line.strip()[:160],
                                        "names_it": bool(re.search(r"\b" + re.escape(name) + r"\b", target_line, re.I)),
                                        "self": target == path and at == n})
                    out["decl"].append({"file": rel(path), "line": n + 1, "name": name, "answers": answers})
        server.close(path)

    server.stop()
    return out


def report(name, r, root, show):
    """Prints one project's summary and its contradicted answers; returns the counts."""
    offered = [x for x in r["inline"] if x["got"]]
    fewer, named = [], []
    for x in offered:
        suggested = [s.lower() for s in x["suggested"]]
        if any("argumentcollection" in a.lower() for a in x["args"]):
            continue
        if x["named"]:
            if missing := [s for s in suggested if s not in x["named"]]:
                named.append((x, missing))
        elif len(x["args"]) < len(suggested):
            fewer.append(x)

    components = {str(p).lower() for p in Path(root).rglob("*.cfc")}
    new_offered = [x for x in r["new"] if x["got"]]
    new_other = []
    for x in new_offered:
        suggestion = "/" + x["got"][:-2].replace(".", "/").lower() + ".cfc"
        written = "/" + x["written"].replace(".", "/").lower() + ".cfc"
        files = {f for f in components if f.endswith(written)}
        # The same file under another spelling (a mapping, a relative path) is not a contradiction.
        if files and not any(f.endswith(suggestion) for f in files) and not any(
                os.path.basename(f) == os.path.basename(suggestion) for f in files):
            new_other.append(x)

    invoke_offered = [x for x in r["invoke"] if x["got"]]
    invoke_unpassed = [x for x in invoke_offered if any(s.lower() not in x["passed"] for s in x["suggested"])]

    decl_up = [d for d in r["decl"] if any(not a["self"] for a in d["answers"])]
    decl_wrong = [d for d in r["decl"] if any(not a["names_it"] for a in d["answers"])]

    latency = sorted(r["latency"]) or [0]
    counts = {
        "calls": len(r["inline"]), "offered": len(offered), "contradicted": len(fewer) + len(named),
        "new": len(r["new"]), "new_offered": len(new_offered), "new_other": len(new_other),
        "invoke": len(r["invoke"]), "invoke_offered": len(invoke_offered), "invoke_unpassed": len(invoke_unpassed),
        "methods": len(r["decl"]), "declared_above": len(decl_up), "declaration_not_naming": len(decl_wrong),
        "errors": len(r["errors"]),
    }
    print(f"== {name}: inline {counts['offered']} offered at {counts['calls']} calls, {counts['contradicted']} contradicted"
          f" | new {counts['new_offered']}/{counts['new']}, {counts['new_other']} another component"
          f" | cfinvoke {counts['invoke_offered']}/{counts['invoke']}, {counts['invoke_unpassed']} not passed"
          f" | declaration {counts['declared_above']} above of {counts['methods']}, {counts['declaration_not_naming']} not naming it"
          f" | ms p50 {statistics.median(latency) * 1000:.1f} p99 {latency[int(len(latency) * .99)] * 1000:.1f}"
          f" max {latency[-1] * 1000:.0f} | errors {counts['errors']}")
    for x in fewer[:show]:
        print(f"  fewer   {x['file']}:{x['line']} {x['call']}({', '.join(x['args'])[:60]}) <- {x['got']}")
    for x, missing in named[:show]:
        print(f"  named   {x['file']}:{x['line']} {x['call']}(...) <- {x['got']}, not passed: {', '.join(missing)}")
    for x in new_other[:show]:
        print(f"  new     {x['file']}:{x['line']} {x['var']} = new {x['written']} <- {x['got']}")
    for x in invoke_unpassed[:show]:
        print(f"  invoke  {x['file']}:{x['line']} method={x['method']} passes {x['passed']} <- {x['got']}")
    for d in decl_wrong[:show]:
        wrong = [f"{a['file']}:{a['line']} {a['text'][:60]}" for a in d["answers"] if not a["names_it"]]
        print(f"  decl    {d['file']}:{d['line']} {d['name']} -> {wrong}")
    for e in r["errors"][:show]:
        print(f"  error   {e}")
    return counts


def checkout(name, repo, sha, frameworks, parent):
    """Fetches a project at its pinned commit, configured as compare.py configures it."""
    root = Path(parent) / name
    root.mkdir()
    subprocess.run(["git", "init", "-q"], cwd=root, check=True)
    subprocess.run(["git", "fetch", "-q", "--depth=1", f"https://github.com/{repo}.git", sha], cwd=root, check=True)
    subprocess.run(["git", "checkout", "-q", "--detach", sha], cwd=root, check=True)
    if frameworks is not None:
        config = ((HERE / "masacms.json").read_text() if name == "masa"
                  else json.dumps({"frameworks": frameworks}))
        (root / ".clif.json").write_text(config)
    return root


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("clif")
    parser.add_argument("projects", nargs="*")
    parser.add_argument("--corpus", help="a directory holding a checkout of each project, by name")
    parser.add_argument("--max-files", type=int, default=1500)
    parser.add_argument("--json", help="a directory to write each project's raw results to")
    parser.add_argument("--show", type=int, default=8, help="contradicted answers listed per kind")
    args = parser.parse_args()

    clif = os.path.abspath(args.clif)
    projects = json.loads((HERE / "projects.json").read_text())
    names = args.projects or list(projects)
    unknown = [n for n in names if n not in projects]
    if unknown:
        sys.exit(f"unknown project: {', '.join(unknown)} (projects.json has {', '.join(projects)})")

    totals = {}
    for name in names:
        with TemporaryDirectory() as tmp:
            if args.corpus:
                root = Path(args.corpus).resolve() / name
                if not root.is_dir():
                    sys.exit(f"{root} is not a checkout of {name}")
            else:
                root = checkout(name, *projects[name], tmp)
            r = check(clif, str(root), args.max_files)
            if args.json:
                Path(args.json).mkdir(parents=True, exist_ok=True)
                (Path(args.json) / f"{name}.json").write_text(json.dumps(r))
            for k, v in report(name, r, str(root), args.show).items():
                totals[k] = totals.get(k, 0) + v

    if len(names) > 1:
        print(f"== all: inline {totals['offered']} offered, {totals['contradicted']} contradicted"
              f" | new {totals['new_offered']}, {totals['new_other']} another component"
              f" | declaration {totals['declaration_not_naming']} not naming the method of {totals['methods']}")


if __name__ == "__main__":
    main()
