//go:build !linux

package processhardening

const supported = false

func apply() error { return nil }
