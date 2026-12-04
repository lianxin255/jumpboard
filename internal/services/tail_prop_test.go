package services

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// tailOracle reads the whole file with the standard library and keeps the
// last n, in the reading direction TailFile's backward scan has to arrive
// at. It takes the whole file at once where TailFile takes 32 KiB blocks
// from the end, so a block boundary handled wrongly shows up as a
// disagreement.
func tailOracle(t *rapid.T, data []byte, n int) []string {
	t.Helper()
	if n <= 0 || len(data) == 0 {
		return nil
	}
	lines := bytes.Split(bytes.TrimSuffix(data, []byte{'\n'}), []byte{'\n'})
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = string(l)
	}
	return out
}

func sameLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func writeLog(t *rapid.T, data []byte) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "jumpboard-tail-")
	if err != nil {
		t.Fatalf("making a temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "access.log")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("writing the log: %v", err)
	}
	return path
}

// drawLog builds a log out of lines of every awkward length: empty
// lines, lines that straddle the 32 KiB read block, and a final newline
// that may or may not be there.
func drawLog(t *rapid.T) []byte {
	count := rapid.IntRange(0, 40).Draw(t, "lines")
	var b bytes.Buffer
	for i := 0; i < count; i++ {
		var body string
		switch rapid.IntRange(0, 5).Draw(t, "kind") {
		case 0:
			body = ""
		case 1:
			body = rapid.StringN(1, 40, 80).Draw(t, "short")
		case 2:
			body = strings.Repeat("x", rapid.IntRange(tailChunk-2, tailChunk+2).Draw(t, "near a block"))
		case 3:
			body = strings.Repeat("y", rapid.IntRange(2*tailChunk-1, 2*tailChunk+1).Draw(t, "two blocks"))
		default:
			body = rapid.StringN(1, 200, 400).Draw(t, "medium")
		}
		b.WriteString(body)
		b.WriteByte('\n')
	}
	if b.Len() > 0 && rapid.Bool().Draw(t, "drop the final newline") {
		b.Truncate(b.Len() - 1)
	}
	return b.Bytes()
}

// Whatever the file looks like, TailFile agrees with a plain line-by-line
// read of the last n lines.
func TestPropTailFileMatchesALineByLineRead(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		data := drawLog(t)
		path := writeLog(t, data)
		n := rapid.IntRange(0, 45).Draw(t, "lines wanted")

		got, err := TailFile(path, n)
		if err != nil {
			t.Fatalf("tailing %d bytes for %d lines: %v", len(data), n, err)
		}
		want := tailOracle(t, data, n)
		if !sameLines(got, want) {
			t.Fatalf("tail of %d bytes for %d lines = %q, want %q", len(data), n, got, want)
		}
	})
}

// Asking for no lines asks for no work: no error, no lines, whatever the
// file holds.
func TestPropTailFileOfNoLinesReadsNothing(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		data := drawLog(t)
		path := writeLog(t, data)
		n := rapid.IntRange(-5, 0).Draw(t, "lines wanted")

		got, err := TailFile(path, n)
		if err != nil {
			t.Fatalf("asking for %d lines of a %d-byte log failed: %v", n, len(data), err)
		}
		if len(got) != 0 {
			t.Fatalf("asking for %d lines returned %q", n, got)
		}
	})
}

// An empty log has no lines and is not an error.
func TestPropTailFileOfAnEmptyLogIsNoLines(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		path := writeLog(t, nil)
		n := rapid.IntRange(1, 100).Draw(t, "lines wanted")

		got, err := TailFile(path, n)
		if err != nil {
			t.Fatalf("tailing an empty log for %d lines: %v", n, err)
		}
		if len(got) != 0 {
			t.Fatalf("an empty log returned %q", got)
		}
	})
}

// A path that is a directory is a broken engine layout, and the log page
// has to be told so: the answer must be an error that names the
// directory, never an empty log. (The fix this guards was motivated by
// Windows, where a directory's Size is 0; on Unix the old code already
// failed, so this pins the promise, not a platform-specific symptom.)
func TestPropADirectoryIsNeverAnEmptyLog(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp("", "jumpboard-tail-")
		if err != nil {
			t.Fatalf("making a temp dir: %v", err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		nested := filepath.Join(dir, "not-a-log")
		if err := os.Mkdir(nested, 0o755); err != nil {
			t.Fatalf("making the directory under test: %v", err)
		}
		n := rapid.IntRange(1, 100).Draw(t, "lines wanted")

		got, err := TailFile(nested, n)
		if err == nil {
			t.Fatalf("a directory returned %q for %d lines, want an error", got, n)
		}
		if got != nil {
			t.Fatalf("a directory returned lines %q alongside its error", got)
		}
		if !strings.Contains(err.Error(), "目录") || !strings.Contains(err.Error(), nested) {
			t.Fatalf("the error does not say it is a directory: %v", err)
		}
	})
}
