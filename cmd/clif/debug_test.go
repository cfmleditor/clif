//go:build !wasip1

package main

import "testing"

func TestSplitBreak(t *testing.T) {
	cases := []struct {
		arg, file, cond string
		line            int
		bad             bool
	}{
		{arg: "index.cfm:12", file: "index.cfm", line: 12},
		{arg: `C:\inetpub\wwwroot\index.cfm:7`, file: `C:\inetpub\wwwroot\index.cfm`, line: 7},
		{arg: "admin/user.cfc:30 if arguments.id eq 5", file: "admin/user.cfc", line: 30, cond: "arguments.id eq 5"},
		{arg: "15", line: 15},
		{arg: "index.cfm:x", bad: true},
		{arg: "index.cfm", bad: true},
	}

	for _, c := range cases {
		file, line, cond, err := splitBreak(c.arg)
		if c.bad {
			if err == nil {
				t.Errorf("%q parsed", c.arg)
			}

			continue
		}

		if err != nil || file != c.file || line != c.line || cond != c.cond {
			t.Errorf("%q = %q, %d, %q, %v", c.arg, file, line, cond, err)
		}
	}
}

func TestDebugAddr(t *testing.T) {
	for in, want := range map[string]string{"5005": "localhost:5005", "cf.local:8000": "cf.local:8000"} {
		if got := debugAddr(in); got != want {
			t.Errorf("debugAddr(%q) = %q", in, got)
		}
	}
}

func TestEveryDebugAliasNamesACommand(t *testing.T) {
	cmds := debugCommands()
	for _, name := range []string{"b", "c", "n", "s", "p", "q", "bt", "where", "finish", "help"} {
		if cmds[name].run == nil {
			t.Errorf("%s does nothing", name)
		}
	}
}
