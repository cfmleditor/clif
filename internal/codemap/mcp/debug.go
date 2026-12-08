package mcp

import "errors"

// driveServer marks debug: it changes nothing on disk, but it stops, steps and
// edits variables in a running server, which others are using. Open-world, and
// not read-only, in MCP's terms, so a client asks before it runs.
var driveServer = map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false, "openWorldHint": true}

var debugTool = tool{
	Name:  "debug",
	Title: "Debug a running CFML server",
	Description: "Step-debug CFML on a running server: Adobe ColdFusion (over JDWP) or Lucee (through its own debugger). " +
		"One session is held between calls. Typical flow: attach; break (file, line); trigger a request " +
		"(it stops at the breakpoint); wait (blocks until a request stops, with a timeout); stack; eval/variables " +
		"to read values; next, step, out or continue; detach. Other requests keep running while one is stopped. " +
		"ALWAYS detach when done: the server holds stopped requests until then. " +
		"Actions: attach, detach, status, break, clear, breakpoints, wait, threads, stack, source, scopes, " +
		"variables, eval, set, next, step, out, continue, pause, catch, watch, unwatch.",
	InputSchema: obj(map[string]any{
		"action": map[string]any{
			"type": "string",
			"enum": []string{
				"attach", "detach", "status", "break", "clear", "breakpoints", "wait", "threads", "stack",
				"source", "scopes", "variables", "eval", "set", "next", "step", "out", "continue", "pause", "catch",
				"watch", "unwatch",
			},
			"description": "What to do.",
		},
		"engine": str("attach: adobe or lucee. Defaults to cfmlEngine in .clif.json, else adobe."),
		"host":   str("attach: the server's host (default localhost)."),
		"port": num("attach: Adobe's JDWP port (default 5005), or Lucee's debugger port (default 10000). " +
			"Adobe needs the JDWP agent in jvm.config."),
		"secret": str("attach, Lucee: the debugger's LUCEE_DAP_SECRET (or set that environment variable)."),
		"path_maps": map[string]any{
			"type": "array", "description": "attach: maps the server's template root to this machine's, so breakpoints and source match.",
			"items": obj(map[string]any{"remote": str("The server's root, e.g. /app."), "local": str("The same root here.")}, "remote", "local"),
		},
		"source_roots": strList("attach: folders searched for a template by its trailing path."),
		"file":         str("break: the template, a path or a trailing part of one (index.cfm, admin/index.cfm)."),
		"line":         num("break: the 1-based line."),
		"function": str("break: instead of file and line, a component's function, stopped at its first statement: " +
			"getName (any component), User.getName, models.User.getName or models/User.cfc:getName. Adobe only."),
		"condition": str("break, watch: stop only when this CFML expression holds, e.g. url.id eq 5, " +
			"arrayLen(items) gt 3 and user.name contains \"Ada\"."),
		"hit_condition": str("break, watch: stop on the nth time the condition holds: 5, or >= 5, > 5, < 5, <= 5, % 3 (every third)."),
		"log_message": str("break: make it a logpoint: write this message (each {expr} filled in from the frame) to the " +
			"events and do not stop the request."),
		"id":     num("clear, unwatch: the breakpoint or watch id (0 or none: every one)."),
		"thread": num("A thread id from status/threads. Default: the stopped thread last reported."),
		"frame":  num("A frame number from stack (0 is innermost). Default: the frame shown at the stop."),
		"expr": str("eval, variables, set, watch: a CFML path such as url.id, variables.user.name, local.items[1] " +
			"(eval also takes expressions: arrayLen(items) gt 2). watch: the variable to stop on when it changes."),
		"value": str("set: the new value as a CFML literal: 5 and 1.5 become numbers, true/false booleans, " +
			"and \"text\" (quoted) or bare text a string. Quote a number to keep it a string (\"007\")."),
		"depth": num("variables/eval: how many levels of structs and arrays to show (default 1)."),
		"class": str("catch: a Java exception class to stop on, or \"off\" (Adobe only)."),
		"timeout_seconds": num("wait: how long to wait for a stop (default 30, at most 120). It returns " +
			"timed_out: true when nothing stopped."),
	}, "action"),
	Annotations: driveServer,
}

func (s *Server) debugAction(a *toolArgs) (any, error) {
	if s.Debug == nil {
		return nil, errors.New("debug is not available: start the server with --allow-debug to offer it")
	}

	return s.Debug(a.raw)
}
