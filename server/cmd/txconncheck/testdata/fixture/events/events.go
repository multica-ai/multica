// Package events stands in for the server's event bus.
package events

type Bus struct{}

func (*Bus) Publish(event string) {}
