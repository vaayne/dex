package durable

import "sync"

type sessionWatch struct {
	mu          sync.Mutex
	current     StoredDocument
	queue       []StoredDocument
	changes     chan StoredDocument
	wake        chan struct{}
	done        chan struct{}
	onClose     func(*sessionWatch)
	stopContext func() bool
	once        sync.Once
}

func newSessionWatch(current StoredDocument, onClose func(*sessionWatch)) *sessionWatch {
	w := &sessionWatch{current: current, changes: make(chan StoredDocument),
		wake: make(chan struct{}, 1), done: make(chan struct{}), onClose: onClose}
	go w.run()
	return w
}

func (w *sessionWatch) Snapshot() StoredDocument {
	w.mu.Lock()
	defer w.mu.Unlock()
	return cloneDocument(w.current)
}

func (w *sessionWatch) Changes() <-chan StoredDocument { return w.changes }

func (w *sessionWatch) send(stored StoredDocument) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.current = cloneDocument(stored)
	w.queue = append(w.queue, stored)
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *sessionWatch) run() {
	defer close(w.changes)
	for {
		w.mu.Lock()
		var value StoredDocument
		hasItems := len(w.queue) != 0
		if hasItems {
			value = w.queue[0]
			w.queue[0] = StoredDocument{}
			w.queue = w.queue[1:]
		}
		w.mu.Unlock()
		if !hasItems {
			select {
			case <-w.wake:
			case <-w.done:
				return
			}
			continue
		}
		select {
		case w.changes <- value:
		case <-w.done:
			return
		}
	}
}

func (w *sessionWatch) stop() {
	w.once.Do(func() {
		close(w.done)
	})
}

func (w *sessionWatch) Close() {
	w.stop()
	w.onClose(w)
}
