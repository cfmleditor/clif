# Website

The GitHub Pages site for clif: plain HTML, CSS and JavaScript with no build
step. `.github/workflows/pages.yml` publishes this directory when a change to it
reaches `main`, at <https://cfmleditor.github.io/clif/>.

## Turning it on (once)

In the repository's **Settings → Pages**, set **Source** to **GitHub Actions**.
Then merge to `main`, or run the *Pages* workflow by hand.

## Preview

```sh
python3 -m http.server -d site 8000
```

## The interest form

A Pages site cannot receive a form itself. Until an endpoint is set, the form
asks for no personal details and opens a prefilled **public** GitHub issue.

To collect names and email addresses privately, create a form with a service
that accepts a JSON `POST` (Formspree, Basin, a Cloudflare Worker of your own)
and put its URL in `data-endpoint` on the form in `index.html`. The fields sent
are `interest`, `name`, `email`, `organisation`, `team`, `message` and
`consent`. The URL is public, so turn on the service's spam protection.

Once it collects personal details, add a short privacy notice saying who holds
them, which service processes them and how to have them deleted.

## Keeping it true

The feature list, formatting and MCP sections, editor instructions and install
commands
restate the root
`README.md`, the tree-sitter-cfml and editor extension READMEs and
[IntelliLucee](https://github.com/quetwo/intellilucee) (a third-party plugin). Update them together.

## The performance tables

To measure again, take a clif release binary and `CFLint-1.5.0-all.jar` from
Maven Central, and check out each project at the commit the table links to.
Delete its `node_modules`, `target`, `vendor` and `bower_components` folders,
then time each of these five times after one warm-up run, and take the median:

```sh
clif lint --format text <project>                                  # exits 1 on findings
java -jar CFLint-1.5.0-all.jar -folder <project> -text -stdout
```

Unset `JAVA_TOOL_OPTIONS` and `_JAVA_OPTIONS` first. When clif or the numbers
change, update the version, commits, date and machine with them.

For formatting, copy out the `.cfc` files that start with `component` or
`interface` and contain no CF tags, and time each tool on a fresh copy of them:

```sh
clif format -w <file>...
box cfformat run <folder>/ --overwrite
```

Time `box version` as well, for CommandBox's start-up share.
