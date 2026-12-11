// SPDX-License-Identifier: Apache-2.0

// Package events is Spoon's in-process event bus: pub/sub over Go channels
// (IMPLEMENTATION_PLAN §1, §3.10). The agent loop, adapters, and passive
// collectors publish Events; subscribers (the stats layer, orchestration, and a
// persistence sink that writes the `events` table) consume them. It is in-process
// by design — Spoon is a single-user local binary; many agents never means many
// machines (§0.7). No Kafka.
package events

import (
	"sync"
	"time"
)

// Event is an immutable record of something that happened. Data carries
// type-specific fields; keep values JSON-serialisable so the persistence sink can
// write them to the `events` table unchanged.
type Event struct {
	Type   string
	Source string
	Time   time.Time
	Data   map[string]any
}

// Bus is an in-process publish/subscribe hub. Safe for concurrent use.
//
// Delivery is best-effort and non-blocking: each subscriber has a buffered
// channel, and a publish to a full/slow subscriber is dropped rather than
// stalling the loop. Subscribers that must not miss events (the persistence sink)
// should drain promptly and size their buffer accordingly.
type Bus struct {
	mu      sync.RWMutex
	nextID  int
	subs    map[int]chan Event
	bufSize int
	closed  bool
}

// New creates a Bus whose subscriber channels are buffered to bufSize.
func New(bufSize int) *Bus {
	if bufSize < 1 {
		bufSize = 1
	}
	return &Bus{
		subs:    make(map[int]chan Event),
		bufSize: bufSize,
	}
}

// Subscribe registers a new subscriber and returns its receive channel plus an
// unsubscribe func. The channel is closed when the subscriber unsubscribes or the
// bus is closed.
func (b *Bus) Subscribe() (<-chan Event, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		ch := make(chan Event)
		close(ch)
		return ch, func() {}
	}
	id := b.nextID
	b.nextID++
	ch := make(chan Event, b.bufSize)
	b.subs[id] = ch
	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if c, ok := b.subs[id]; ok {
				delete(b.subs, id)
				close(c)
			}
		})
	}
	return ch, unsub
}

// Publish delivers ev to every current subscriber. Non-blocking: a subscriber
// whose buffer is full drops this event rather than stalling the publisher.
func (b *Bus) Publish(ev Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for _, ch := range b.subs {
		select {
		case ch <- ev:
		default:
			// Slow subscriber: drop rather than block the agent loop.
		}
	}
}

// Close shuts the bus down and closes all subscriber channels. Publishes after
// Close are no-ops.
func (b *Bus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for id, ch := range b.subs {
		delete(b.subs, id)
		close(ch)
	}
}
