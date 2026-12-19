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
		for i := len(chunk) - 1; i >= 0; i-- {
			if chunk[i] != '\n' {
				continue
			}
			// A trailing newline terminates the last line without starting
			// another. Negative counts keep the previous behavior and stop at
			// the first newline.
			if lines > 0 && start+int64(i)+1 == size {
				continue
			}
			// Check before decrementing so math.MinInt cannot overflow.
			if lines <= 1 {
				return start + int64(i) + 1, nil
			}
			lines--
		}
		end = start
	}
	return 0, nil
}
