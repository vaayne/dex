package cliproc_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/cliproc"
)

func TestStderrTail(t *testing.T) {
	t.Parallel()

	var tail cliproc.StderrTail
	prefix := bytes.Repeat([]byte("a"), cliproc.StderrLimit)
	if _, err := tail.Write(prefix); err != nil {
		t.Fatal(err)
	}
	if _, err := tail.Write([]byte("1end\xff")); err != nil {
		t.Fatal(err)
	}
	got := tail.String()
	if len(got) != cliproc.StderrLimit || !strings.HasSuffix(got, "1end?") {
		t.Fatalf("unexpected stderr tail (%d bytes): suffix=%q", len(got), got[max(0, len(got)-16):])
	}

	huge := append(bytes.Repeat([]byte("b"), cliproc.StderrLimit+100), []byte("tail")...)
	if _, err := tail.Write(huge); err != nil {
		t.Fatal(err)
	}
	if got = tail.String(); len(got) != cliproc.StderrLimit || !strings.HasSuffix(got, "tail") {
		t.Fatalf("unexpected truncated stderr tail (%d bytes)", len(got))
	}
}
