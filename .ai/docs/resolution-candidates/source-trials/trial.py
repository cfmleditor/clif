"""Print a unified diff for one pinned source file. Never modify the input."""
import argparse
import difflib
import hashlib
import re
import sys
from pathlib import Path

FILES = {
    "testbox": ("system/Expectation.cfc",
                "e06520356578a204c24eed42c50461e37bdceb41c743660c26c25c20618f6ef8"),
    "wheels": ("cli/src/commands/wheels/generate/route.cfc",
               "2c8719d5cfade8cd82d35a19c8a2b1a547c16abe6318be4882ab5db07f684501"),
    "lucee": ("test/tickets/LDEV6377_regression.cfm",
              "55e658412fcfc529f407c652a5dbbd1420ce3deb0264a07eb176b9c9457eae37"),
}


def edit(project, source):
    if project == "testbox":
        return source.replace("#getStringName(", "#variables.assert.getStringName(")
    if project == "wheels":
        run, marker, helpers = source.partition("private struct function parseRouteArgument")
        return run + marker + helpers.replace(
            "details.error(", 'application.wirebox.getInstance("DetailOutputService@wheels-cli").error('
        )
    source = re.sub(r"(?m)^(\s*)writeln\((.*)\);$", r"\1writeOutput(\2 & chr(10));", source)
    source = source.replace("typeof(result)", '(isNull(result) ? "null" : getMetadata(result).getName())')
    return source.replace("isString(result)", '!isNull(result) && isInstanceOf(result, "java.lang.String")')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("project", choices=FILES)
    parser.add_argument("root", type=Path)
    args = parser.parse_args()
    path, expected = FILES[args.project]
    data = (args.root / path).read_bytes()
    if hashlib.sha256(data).hexdigest() != expected:
        sys.exit(f"{path} differs from the pinned input. Check the revision and line endings.")
    before = data.decode("utf-8")
    after = edit(args.project, before)
    sys.stdout.writelines(difflib.unified_diff(
        before.splitlines(True), after.splitlines(True), "a/" + path, "b/" + path
    ))


if __name__ == "__main__":
    main()
