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

func TestSplitBreakOptions(t *testing.T) {
	rest, o := splitBreakOptions("index.cfm:24 if total gt 1 hit >= 3 log total is {total}")
	if rest != "index.cfm:24 if total gt 1" || o.HitCondition != ">= 3" || o.LogMessage != "total is {total}" {
		t.Errorf("rest = %q, options = %+v", rest, o)
	}

	// A condition holding the words is left whole.
	rest, o = splitBreakOptions("a.cfm:3 if state eq hit count")
	if rest != "a.cfm:3 if state eq hit count" || o.HitCondition != "" || o.LogMessage != "" {
		t.Errorf("rest = %q, options = %+v", rest, o)
	}

	rest, o = splitBreakOptions(`a.cfm:3 if action eq log out`)
	if rest != "a.cfm:3 if action eq log out" || o.LogMessage != "" {
		t.Errorf("rest = %q, options = %+v", rest, o)
	}

	rest, o = splitBreakOptions(`a.cfm:3 if x eq 1 log "x is {x}"`)
	if rest != "a.cfm:3 if x eq 1" || o.LogMessage != "x is {x}" {
		t.Errorf("rest = %q, options = %+v", rest, o)
	}

	rest, o = splitBreakOptions("index.cfm:24")
	if rest != "index.cfm:24" || o.HitCondition != "" || o.LogMessage != "" {
		t.Errorf("rest = %q, options = %+v", rest, o)
	}
}

func TestValidateDAPListenAddr(t *testing.T) {
	cases := []struct {
		addr             string
		allowNonLoopback bool
		wantErr          bool
	}{
		{addr: "127.0.0.1:4711", allowNonLoopback: false, wantErr: false},
		{addr: "localhost:4711", allowNonLoopback: false, wantErr: false},
		{addr: "[::1]:4711", allowNonLoopback: false, wantErr: false},
		{addr: ":4711", allowNonLoopback: false, wantErr: true},
		{addr: "0.0.0.0:4711", allowNonLoopback: false, wantErr: true},
		{addr: "[::]:4711", allowNonLoopback: false, wantErr: true},
		{addr: "192.168.1.10:4711", allowNonLoopback: false, wantErr: true},
		{addr: "0.0.0.0:4711", allowNonLoopback: true, wantErr: false},
		{addr: ":4711", allowNonLoopback: true, wantErr: false},
		{addr: "not-a-host-port", allowNonLoopback: true, wantErr: true},
	}

	for _, tc := range cases {
		_, err := validateDAPListenAddr(tc.addr, tc.allowNonLoopback)
		if (err != nil) != tc.wantErr {
			t.Errorf("validateDAPListenAddr(%q, %v): err=%v, wantErr=%v", tc.addr, tc.allowNonLoopback, err, tc.wantErr)
		}
	}
}

func TestListenDAPRefusesNonLoopbackByDefault(t *testing.T) {
	if err := listenDAP(&debugFlags{listen: "0.0.0.0:0", addr: "localhost:5005", dap: true}); err == nil {
		t.Fatal("listenDAP accepted 0.0.0.0:0 without --allow-non-loopback")
	}
}
