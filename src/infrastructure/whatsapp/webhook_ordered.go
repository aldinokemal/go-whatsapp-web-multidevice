package whatsapp

import "sync"

// orderedWebhookQueue delivers webhooks for the same key one after another, in
// the order they were queued. Deliveries for different keys still run in
// parallel.
//
// It is for state-transition events (archive=true then archive=false): with a
// goroutine per event, a first delivery stuck in retry backoff could reach the
// receiver after the second one and leave it with the stale state.
type orderedWebhookQueue struct {
	mu    sync.Mutex
	tails map[string]chan struct{}
}

func newOrderedWebhookQueue() *orderedWebhookQueue {
	return &orderedWebhookQueue{tails: make(map[string]chan struct{})}
}

// Go runs fn in the background after every fn queued earlier for key has
// returned. Callers must queue in event order, so Go is called from the event
// handler itself, not from another goroutine.
func (q *orderedWebhookQueue) Go(key string, fn func()) {
	done := make(chan struct{})

	q.mu.Lock()
	prev := q.tails[key]
	q.tails[key] = done
	q.mu.Unlock()

	go func() {
		defer func() {
			q.mu.Lock()
			if q.tails[key] == done {
				delete(q.tails, key)
			}
			q.mu.Unlock()
			close(done)
		}()

		if prev != nil {
			<-prev
		}
		fn()
	}()
}
