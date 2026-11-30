package change_test

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/change"
)

func TestUserReceivesAllTopicsAfterBurst(t *testing.T) {
	t.Parallel()
	var broker change.Broker
	slow, drainSlow, cancelSlow := broker.Subscribe()
	defer cancelSlow()
	fast, drainFast, cancelFast := broker.Subscribe()
	defer cancelFast()
	want := []change.Topic{change.TopicArtifacts, change.TopicAutomations, change.TopicBoard, change.TopicBots, change.TopicSessions}

	// Neither reader consumes a wake while publishers run.
	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for _, topic := range want {
			wg.Go(func() {
				for range 1000 {
					broker.Publish(topic)
				}
			})
		}
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a slow reader blocked publishers")
	}
	for wake, drain := range map[<-chan struct{}]func() []change.Topic{slow: drainSlow, fast: drainFast} {
		select {
		case <-wake:
		default:
			t.Fatal("no wake for dirty topics")
		}
		if got := drain(); !slices.Equal(got, want) {
			t.Fatalf("topics = %v, want %v", got, want)
		}
		select {
		case <-wake:
			t.Fatal("burst queued more than one wake")
		default:
		}
		if got := drain(); len(got) != 0 {
			t.Fatalf("drained topics remain: %v", got)
		}
	}
	broker.Publish(change.TopicBots)
	select {
	case <-fast:
		if got := drainFast(); !slices.Equal(got, []change.Topic{change.TopicBots}) {
			t.Fatalf("next publish: %v", got)
		}
	default:
		t.Fatal("no wake after drain")
	}
}

func TestUserCanUnsubscribeTwice(t *testing.T) {
	t.Parallel()
	var broker change.Broker
	wake, drain, cancel := broker.Subscribe()
	other, drainOther, cancelOther := broker.Subscribe()
	defer cancelOther()
	cancel()
	cancel()
	broker.Publish(change.TopicBoard)
	if _, open := <-wake; open || len(drain()) != 0 {
		t.Fatal("canceled reader still receives updates")
	}
	select {
	case <-other:
		if got := drainOther(); !slices.Equal(got, []change.Topic{change.TopicBoard}) {
			t.Fatalf("other reader got %v", got)
		}
	default:
		t.Fatal("cancel affected another reader")
	}
}
