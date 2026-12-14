package services

import (
	"bytes"
	"fmt"
	"os"
	"strings"
)

// tailChunk is how much of a file is read at a time, from the end.
const tailChunk = 32 << 10

// TailFile returns the last n lines of a file.
//
// It reads backwards in blocks rather than the whole file, so that a
// multi-gigabyte access log costs no more than a small one.
func TailFile(path string, n int) ([]string, error) {
	if n <= 0 {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// A directory where a log file should be is a broken engine layout,
	// not an empty log. On Windows a directory's Size is 0, so treating
	// size==0 as empty would hide the error the log page must show.
	if st.IsDir() {
		return nil, fmt.Errorf("%s 是目录，不是日志文件", path)
	}
	size := st.Size()
	if size == 0 {
		return nil, nil
	}

	// A geometric sequence of reads bounds total IO and copying by a
	// constant multiple of the final window, even for a single long line.
	for width := min(size, int64(tailChunk)); ; width += min(width, size-width) {
		data := make([]byte, width)
		if _, err := f.ReadAt(data, size-width); err != nil {
			return nil, err
		}
		if width < size && bytes.Count(data, []byte{'\n'}) <= n {
			continue // the first line of this window may be incomplete
		}

		content, terminated := strings.CutSuffix(string(data), "\n")
		lines := strings.Split(content, "\n")
		if len(lines) > n {
			lines = lines[len(lines)-n:]
		}
		for i := range lines {
			if i < len(lines)-1 || terminated {
				lines[i] = strings.TrimSuffix(lines[i], "\r")
			}
		}
		return lines, nil
	}
}
