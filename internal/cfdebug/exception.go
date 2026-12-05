package cfdebug

import (
	"errors"
	"strconv"
	"strings"

	"github.com/cfmleditor/clif/internal/jdwp"
)

// ExceptionDetails describes the exception a thread is stopped on.
type ExceptionDetails struct {
	// Type is the Java class name, as thrown.
	Type    string
	Message string
	// Stack is the stack trace, one "at class.method(File:line)" per line,
	// cut after maxTrace frames.
	Stack string
	// Causes lists the exception's cause, then that one's, and so on.
	Causes []ExceptionDetails
}

// maxTrace caps the frames of a stack trace read from the server, and maxCauses
// the chain followed.
const (
	maxTrace  = 60
	maxCauses = 4
)

// ExceptionInfo describes the exception a catchpoint stopped thread t on
// (0: the most recent stop). A thread stopped for any other reason has none.
func (s *Session) ExceptionInfo(t ThreadID) (ExceptionDetails, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := s.heldLive(t)
	if err != nil {
		return ExceptionDetails{}, err
	}

	if st.exc == 0 {
		return ExceptionDetails{}, errors.New("the thread is not stopped on an exception")
	}

	return s.exceptionDetails(st.thread, st.exc), nil
}

func (s *Session) exceptionDetails(th, exc jdwp.ObjectID) ExceptionDetails {
	d := s.throwable(th, exc)

	for cur, i := exc, 0; i < maxCauses; i++ {
		cause, err := s.invoke(th, cur, "getCause", "()Ljava/lang/Throwable;")
		if err != nil || cause.IsNull() || cause.Obj == cur {
			break
		}

		d.Causes = append(d.Causes, s.throwable(th, cause.Obj))
		cur = cause.Obj
	}

	return d
}

// throwable describes one exception, without its causes.
func (s *Session) throwable(th, exc jdwp.ObjectID) ExceptionDetails {
	d := ExceptionDetails{Type: "exception"}

	if rt, err := s.conn.ObjectType(exc); err == nil {
		d.Type = className(s.classSig(s.class(rt, "")))
	}

	if msg, err := s.invoke(th, exc, "getMessage", "()Ljava/lang/String;"); err == nil && !msg.IsNull() {
		d.Message, _ = s.conn.StringValue(msg.Obj)
	}

	d.Stack = s.stackText(th, exc)

	return d
}

// stackText reads Throwable.getStackTrace() as text.
func (s *Session) stackText(th, exc jdwp.ObjectID) string {
	arr, err := s.invoke(th, exc, "getStackTrace", "()[Ljava/lang/StackTraceElement;")
	if err != nil || arr.IsNull() {
		return ""
	}

	n, err := s.conn.ArrayLength(arr.Obj)
	if err != nil || n == 0 {
		return ""
	}

	shown := min(n, maxTrace)

	vals, err := s.conn.ArrayValues(arr.Obj, 0, shown)
	if err != nil {
		return ""
	}

	var b strings.Builder

	for _, v := range vals {
		text, err := s.text(th, v)
		if err != nil {
			break
		}

		b.WriteString("at " + text + "\n")
	}

	if n > shown {
		b.WriteString("... ")
		b.WriteString(strconv.Itoa(n-shown) + " more\n")
	}

	return b.String()
}
