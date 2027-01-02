package dapclient

import (
	"bufio"
	"strings"
	"testing"
)

func TestRound4_ReadMessageRejectsNegativeAndDuplicateContentLength(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{
		"Content-Length: -5\r\nContent-Length: 2\r\n\r\n{}",
		"Content-Length: -1\r\n\r\n",
		"Content-Length: 2\r\nContent-Length: 2\r\n\r\n{}",
	} {
		if _, err := readMessage(bufio.NewReader(strings.NewReader(raw))); err == nil {
			t.Errorf("readMessage(%q) succeeded, want error", raw)
		}
	}
}
