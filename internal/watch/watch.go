// Package watch provides a latest-value-wins cell with change notification.
//
// A Watch lets a producer publish values without ever blocking, while the consumer only ever
// observes the most recent one. It replaces the tokio watch channels used by the original
// bridge: reader goroutines call Send, and the wheel goroutine either selects on Notify or
// polls HasChanged.
package watch

import "sync"

// Watch holds the most recent value of type T and tracks whether the consumer has seen it.
// It is intended for a single consumer.
type Watch[T any] struct {
	mu      sync.Mutex
	value   T
	changed bool
	notify  chan struct{}
}

// New creates a Watch holding initial. The initial value is considered already seen.
func New[T any](initial T) *Watch[T] {
	return &Watch[T]{value: initial, notify: make(chan struct{}, 1)}
}

// Send publishes a new value and wakes the consumer. It never blocks.
func (w *Watch[T]) Send(v T) {
	w.mu.Lock()
	w.value = v
	w.changed = true
	w.mu.Unlock()

	select {
	case w.notify <- struct{}{}:
	default:
	}
}

// Get returns the latest value without marking it as seen.
func (w *Watch[T]) Get() T {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.value
}

// HasChanged reports whether a value was sent since the last Take.
func (w *Watch[T]) HasChanged() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.changed
}

// Take returns the latest value and marks it as seen.
func (w *Watch[T]) Take() T {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.changed = false
	return w.value
}

// Notify returns a channel that receives a token whenever Send has been called since the
// token was last consumed.
func (w *Watch[T]) Notify() <-chan struct{} {
	return w.notify
}
