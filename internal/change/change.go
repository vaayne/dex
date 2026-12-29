// Package change sends transient cache invalidation hints. Clients read current state on reconnect.
package change

import (
	"maps"
	"slices"
	"sync"
)

type Topic string

const (
	TopicPrompts     Topic = "prompts"
	TopicBots        Topic = "bots"
	TopicSettings    Topic = "settings"
	TopicSessions    Topic = "sessions"
	TopicBoard       Topic = "board"
	TopicAutomations Topic = "automations"
	TopicArtifacts   Topic = "artifacts"
)

type Broker struct {
	mu   sync.Mutex
	subs map[*subscription]struct{}
}

type subscription struct {
	wake  chan struct{}
	dirty map[Topic]struct{}
	user  string
}

// Publish marks topics dirty on the single-user stream.
func (b *Broker) Publish(topics ...Topic) {
	b.PublishFor("", topics...)
}

// PublishFor marks topics dirty for this user only. A nil broker disables hints.
func (b *Broker) PublishFor(user string, topics ...Topic) {
	if b == nil || len(topics) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for sub := range b.subs {
		if sub.user != user {
			continue
		}
		for _, topic := range topics {
			sub.dirty[topic] = struct{}{}
		}
		select {
		case sub.wake <- struct{}{}:
		default:
		}
	}
}

// HasSubscribers reports whether a publisher needs to compute optional hints.
func (b *Broker) HasSubscribers() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs) != 0
}

// Subscribe registers a reader. Call drain after a wake and cancel when done.
// Cancel closes the wake channel and is safe to call more than once.
func (b *Broker) Subscribe() (wake <-chan struct{}, drain func() []Topic, cancel func()) {
	return b.SubscribeFor("")
}

// SubscribeFor registers a reader in the same scope as PublishFor.
func (b *Broker) SubscribeFor(user string) (wake <-chan struct{}, drain func() []Topic, cancel func()) {
	sub := &subscription{wake: make(chan struct{}, 1), dirty: make(map[Topic]struct{}), user: user}
	b.mu.Lock()
	if b.subs == nil {
		b.subs = make(map[*subscription]struct{})
	}
	b.subs[sub] = struct{}{}
	b.mu.Unlock()
	return sub.wake, func() []Topic {
			b.mu.Lock()
			topics := slices.Collect(maps.Keys(sub.dirty))
			clear(sub.dirty)
			b.mu.Unlock()
			slices.Sort(topics)
			return topics
		}, func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if _, ok := b.subs[sub]; ok {
				delete(b.subs, sub)
				close(sub.wake)
			}
		}
}
