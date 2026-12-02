package whatsapp

import "sync"

// maxPendingOrderedWebhooks bounds the deliveries one key can have waiting.
// With coalescing this is the number of distinct chats with a change still
// waiting behind a slow endpoint.
const maxPendingOrderedWebhooks = 1000

// orderedWebhookQueue delivers webhooks for the same key one after another, in
// the order they were queued, using one worker per key while it has work.
// Deliveries for different keys run in parallel.
//
// It is for state-transition events (archive=true then archive=false): with a
// goroutine per event, a first delivery stuck in retry backoff could reach the
// receiver after the second one and leave it with the stale state.
type orderedWebhookQueue struct {
	mu         sync.Mutex
	keys       map[string]*orderedWebhookKey
	maxPending int
}

type orderedWebhookKey struct {
	pending []orderedWebhook
}

type orderedWebhook struct {
	coalesce string
	run      func()
}

func newOrderedWebhookQueue(maxPending int) *orderedWebhookQueue {
	return &orderedWebhookQueue{keys: make(map[string]*orderedWebhookKey), maxPending: maxPending}
}

// Go queues run behind every delivery queued earlier for key. Callers must
// queue in event order, so Go is called from the event handler itself.
//
// A delivery that is still waiting and has the same non-empty coalesce value
// is dropped in favour of run: only the latest state of a chat has to reach
// the receiver. A delivery that already started is never dropped.
//
// Go returns false, without queuing, when key already has maxPending
// deliveries waiting.
func (q *orderedWebhookQueue) Go(key, coalesce string, run func()) bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	k, active := q.keys[key]
	if !active {
		k = &orderedWebhookKey{}
	}

	if coalesce != "" {
		for i, waiting := range k.pending {
			if waiting.coalesce == coalesce {
				k.pending = append(k.pending[:i], k.pending[i+1:]...)
				break
			}
		}
	}

	if len(k.pending) >= q.maxPending {
		return false
	}
	k.pending = append(k.pending, orderedWebhook{coalesce: coalesce, run: run})

	if !active {
		q.keys[key] = k
		go q.drain(key, k)
	}
	return true
}

// drain runs the deliveries of key until none is left, then forgets the key.
func (q *orderedWebhookQueue) drain(key string, k *orderedWebhookKey) {
	for {
		q.mu.Lock()
		if len(k.pending) == 0 {
			delete(q.keys, key)
			q.mu.Unlock()
			return
		}
		next := k.pending[0]
		k.pending = k.pending[1:]
		q.mu.Unlock()

		next.run()
	}
}
