package cfdap

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// DefaultLuceeAddr is where Lucee's Extension Debugger listens unless
// LUCEE_DAP_HOST and LUCEE_DAP_PORT say otherwise.
const DefaultLuceeAddr = "localhost:10000"

// LuceeAddr completes a "host:port" the user gave, either part of which may be
// empty, with Lucee's defaults. Handles IPv6 literals such as "[::1]:10000" or "::1".
func LuceeAddr(connect string) string {
	host, port := "localhost", "10000"
	if connect == "" {
		return net.JoinHostPort(host, port)
	}

	if h, p, err := net.SplitHostPort(connect); err == nil {
		if h != "" {
			host = h
		}

		if p != "" {
			port = p
		}

		return net.JoinHostPort(host, port)
	}

	switch {
	case strings.HasPrefix(connect, "[") && strings.HasSuffix(connect, "]"):
		host = connect[1 : len(connect)-1]
	case strings.Count(connect, ":") == 1:
		h, p, _ := strings.Cut(connect, ":")
		if h != "" {
			host = h
		}

		if p != "" {
			port = p
		}
	default:
		host = connect
	}

	return net.JoinHostPort(host, port)
}

// Proxy bridges a DAP client on in/out to the debug adapter Lucee runs inside
// the server (its Extension Debugger, a TCP server that speaks DAP), so one
// `clif debug --dap` serves both engines. Messages pass through untouched
// except the client's attach request, which is put in Lucee's terms
// (rewriteAttach).
//
// Lucee's own debugger does the debugging: nothing here reads the JVM. The one
// thing assumed of the wire, which Lucee's documentation does not state, is
// that it is DAP's usual Content-Length framing.
func Proxy(in io.Reader, out io.Writer, addr string) error {
	tr := newTracer()
	defer tr.Close()

	d := net.Dialer{Timeout: 10 * time.Second}

	conn, err := d.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		err = fmt.Errorf("cannot connect to Lucee's debugger at %s: %w (is the Extension Debugger installed, LUCEE_DAP_SECRET set, and the port reachable?)", addr, err)
		refuse(in, out, err)

		return err
	}

	defer func() { _ = conn.Close() }()

	toClient := make(chan error, 1)
	toClientDone := make(chan struct{})

	go func() {
		defer close(toClientDone)

		br := bufio.NewReader(conn)

		for {
			b, err := readMessage(br)
			if err != nil {
				toClient <- err

				return
			}

			tr.line("->", string(b))

			if err := writeFrame(out, b); err != nil {
				toClient <- err

				return
			}
		}
	}()

	toServer := make(chan error, 1)

	go func() {
		br := bufio.NewReader(in)

		for {
			b, err := readMessage(br)
			if err != nil {
				toServer <- err

				return
			}

			tr.line("<-", string(b))

			if err := writeFrame(conn, rewriteAttach(b)); err != nil {
				toServer <- err

				return
			}
		}
	}()

	select {
	case err := <-toServer:
		// Close conn and wait briefly for the server-to-client reader to exit
		// so it cannot write to out after Proxy returns, without hanging
		// forever if out itself is stalled.
		_ = conn.Close()

		select {
		case <-toClientDone:
		case <-time.After(2 * time.Second):
		}

		if errors.Is(err, io.EOF) {
			return nil
		}

		return err
	case err := <-toClient:
		// The server went away mid-session.
		_ = writeFrame(out, []byte(`{"seq":1,"type":"event","event":"terminated"}`))

		if c, ok := in.(io.Closer); ok {
			_ = c.Close()
		}

		if errors.Is(err, io.EOF) {
			return nil
		}

		return err
	}
}

// refuse answers the client's first request with the failure, so the editor
// shows why instead of a dead adapter.
func refuse(in io.Reader, out io.Writer, cause error) {
	b, err := readMessage(bufio.NewReader(in))
	if err != nil {
		return
	}

	var r request
	if json.Unmarshal(b, &r) != nil {
		return
	}

	ok := false
	m := &message{Type: "response", ReqSeq: r.Seq, Command: r.Command, Success: &ok, Message: cause.Error()}

	if data, err := json.Marshal(m); err == nil {
		_ = writeFrame(out, data)
	}
}

func writeFrame(w io.Writer, data []byte) error {
	_, err := fmt.Fprintf(w, "Content-Length: %d\r\n\r\n", len(data))
	if err != nil {
		return err
	}

	_, err = w.Write(data)

	return err
}

// clifOnlyKeys are the attach arguments clif's own adapter reads; Lucee's has
// no use for them.
var clifOnlyKeys = []string{"host", "pathMappings", "sourceRoots", "suspendAll", "javaFrames", "allThreads", "cfmlEngine"}

// rewriteAttach turns an attach request in clif's terms into Lucee's: host
// becomes hostName, and pathMappings (server root, local root) become
// pathTransforms (idePrefix, serverPrefix). Anything the user already wrote in
// Lucee's terms (hostName, secret, pathTransforms, logLevel, ...) is kept, and
// every other message is returned as it came.
func rewriteAttach(body []byte) []byte {
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return body
	}

	var typ, cmd string

	_ = json.Unmarshal(m["type"], &typ)
	_ = json.Unmarshal(m["command"], &cmd)

	if typ != "request" || cmd != "attach" {
		return body
	}

	args := map[string]json.RawMessage{}
	if len(m["arguments"]) > 0 {
		if json.Unmarshal(m["arguments"], &args) != nil {
			return body
		}

		if args == nil {
			args = map[string]json.RawMessage{}
		}
	}

	if _, has := args["hostName"]; !has {
		if h, ok := args["host"]; ok {
			args["hostName"] = h
		}
	}

	if _, has := args["pathTransforms"]; !has {
		type transform struct {
			IDEPrefix    string `json:"idePrefix"`
			ServerPrefix string `json:"serverPrefix"`
		}

		var maps []struct {
			RemoteRoot string `json:"remoteRoot"`
			LocalRoot  string `json:"localRoot"`
		}

		_ = json.Unmarshal(args["pathMappings"], &maps)

		ts := make([]transform, 0, len(maps)+len(DefaultPathMaps))
		for _, pm := range maps {
			ts = append(ts, transform{IDEPrefix: pm.LocalRoot, ServerPrefix: pm.RemoteRoot})
		}

		for _, pm := range DefaultPathMaps {
			ts = append(ts, transform{IDEPrefix: pm.Local, ServerPrefix: pm.Remote})
		}

		if len(ts) > 0 {
			if data, err := json.Marshal(ts); err == nil {
				args["pathTransforms"] = data
			}
		}
	}

	for _, k := range clifOnlyKeys {
		delete(args, k)
	}

	data, err := json.Marshal(args)
	if err != nil {
		return body
	}

	m["arguments"] = data

	out, err := json.Marshal(m)
	if err != nil {
		return body
	}

	return out
}
