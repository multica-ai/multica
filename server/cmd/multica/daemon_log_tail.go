package main

import "io"

// daemonLogTailStart finds the initial offset for Windows daemon logs.
// Unix delegates this to tail.
func daemonLogTailStart(f io.ReaderAt, size int64, lines int) (int64, error) {
	if lines == 0 {
		return size, nil
	}
	buf := make([]byte, 8192)
	for end := size; end > 0; {
		start := max(0, end-int64(len(buf)))
		chunk := buf[:end-start]
		if _, err := f.ReadAt(chunk, start); err != nil {
			return 0, err
		}
		// A trailing newline terminates the last line without starting another.
		for i := len(chunk) - 1; i >= 0; i-- {
			if chunk[i] != '\n' || start+int64(i)+1 == size {
				continue
			}
			lines--
			if lines <= 0 {
				return start + int64(i) + 1, nil
			}
		}
		end = start
	}
	return 0, nil
}
