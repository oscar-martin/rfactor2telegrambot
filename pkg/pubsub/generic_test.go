package pubsub

import (
	"testing"
	"time"
)

func TestSubscribeLatestNeverBlocksAndKeepsLastValue(t *testing.T) {
	ps := NewPubSub[int]()
	ch := ps.SubscribeLatest("t")

	done := make(chan struct{})
	go func() {
		for i := 1; i <= 100; i++ {
			ps.Publish("t", i)
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked on a SubscribeLatest subscriber that does not read")
	}

	if got := <-ch; got != 100 {
		t.Fatalf("got %d, want the last published value 100", got)
	}
	select {
	case v := <-ch:
		t.Fatalf("unexpected extra value %d", v)
	default:
	}
}

func TestSubscribeDeliversEveryValue(t *testing.T) {
	ps := NewPubSub[int]()
	ch := ps.Subscribe("t")
	go func() {
		for i := 0; i < 10; i++ {
			ps.Publish("t", i)
		}
	}()
	for i := 0; i < 10; i++ {
		if got := <-ch; got != i {
			t.Fatalf("got %d, want %d", got, i)
		}
	}
}

func TestSlowBlockingSubscriberDoesNotBlockOtherTopics(t *testing.T) {
	ps := NewPubSub[int]()
	_ = ps.Subscribe("slow") // never read
	fast := ps.SubscribeLatest("fast")

	go ps.Publish("slow", 1)
	time.Sleep(10 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		ps.Publish("fast", 2)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("a blocked subscriber on another topic blocked Publish")
	}
	if got := <-fast; got != 2 {
		t.Fatalf("got %d, want 2", got)
	}
}
