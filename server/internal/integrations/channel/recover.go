package channel

import (
	"log/slog"
	"runtime/debug"
)

// RecoverPanic keeps a panic in the calling function from ending the server
// process: it logs the panic with its stack, and the function returns the
// current values of its results, so an unnamed error result comes back nil.
//
// Channel work runs on its own goroutines, outside the HTTP middleware that
// recovers request handlers. Defer it, directly, in the function that handles
// ONE inbound message, so the adapter acknowledges that message and moves on
// to the next one; a panic that reached the receive loop instead would have
// the platform redeliver the same message after every reconnect. Every
// goroutine started on behalf of a message needs its own.
func RecoverPanic(logger *slog.Logger, work string, attrs ...any) {
	r := recover()
	if r == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	logger.Error("channel: recovered a panic", append([]any{
		"work", work,
		"panic", r,
		"stack", string(debug.Stack()),
	}, attrs...)...)
}
