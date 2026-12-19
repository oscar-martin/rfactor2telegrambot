package pubsub

import (
	"sync"
)

type subscription[T any] struct {
	ch chan T
	// latest marks a conflating subscription: it keeps only the most recent
	// value and never blocks the publisher.
	latest bool
}

type PubSub[T any] struct {
	mu   sync.Mutex
	subs map[string][]subscription[T]
}

func NewPubSub[T any]() *PubSub[T] {
	return &PubSub[T]{
		subs: make(map[string][]subscription[T]),
	}
}

// Subscribe returns a channel that receives every value published on topic.
// Publish blocks until the subscriber reads the value, so use it only for
// events that must not be lost (session started, first driver entered...).
func (ps *PubSub[T]) Subscribe(topic string) <-chan T {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ch := make(chan T)
	ps.subs[topic] = append(ps.subs[topic], subscription[T]{ch: ch})
	return ch
}

// SubscribeLatest returns a channel that holds only the most recent value
// published on topic. A slow subscriber skips intermediate values instead of
// blocking the publisher. Use it for state snapshots (standings, session info,
// car positions) where only the last value matters.
func (ps *PubSub[T]) SubscribeLatest(topic string) <-chan T {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ch := make(chan T, 1)
	ps.subs[topic] = append(ps.subs[topic], subscription[T]{ch: ch, latest: true})
	return ch
}

// Publish delivers data to every subscriber of topic. The lock is not held
// while sending, so a blocked subscriber does not block other topics.
func (ps *PubSub[T]) Publish(topic string, data T) {
	ps.mu.Lock()
	subs := ps.subs[topic]
	ps.mu.Unlock()

	for _, sub := range subs {
		if sub.latest {
			publishLatest(sub.ch, data)
		} else {
			sub.ch <- data
		}
	}
}

func publishLatest[T any](ch chan T, data T) {
	for {
		select {
		case ch <- data:
			return
		default:
		}
		// the buffer holds a stale value: drop it and retry
		select {
		case <-ch:
		default:
		}
	}
}
