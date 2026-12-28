package whatsapp

import (
	"context"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
)

// Chatwoot orders a conversation by when each message was created there, so the
// order of the forwards is the order agents read. Message tasks run side by
// side: without turns, a text overtakes the photo sent just before it while the
// photo is still downloading.
//
// The event handler reserves a turn per message, in the order WhatsApp
// delivered them to the device, and the forward waits until the earlier turns
// of its chat are over. Other chats and devices are not affected.

const (
	chatwootForwardTimeout = 30 * time.Second
	// chatwootTurnTimeout releases a message whose predecessors take too long.
	chatwootTurnTimeout = 30 * time.Second
	// chatwootMaxWaitingTurns bounds the forwards of all chats that wait for a
	// turn or, after it, for a forward slot. Past it a message does not wait
	// for its turn.
	chatwootMaxWaitingTurns = 256
)

type chatwootTurnKey struct{ device, chat string }

// chatwootTurns holds the newest unfinished turn of each chat.
type chatwootTurns struct {
	mu      sync.Mutex
	last    map[chatwootTurnKey]*chatwootTurn
	waiting chan struct{}
	timeout time.Duration
}

type chatwootTurn struct {
	turns *chatwootTurns
	key   chatwootTurnKey
	ready chan struct{} // closed when the earlier turns of the chat are over

	// Guarded by turns.mu.
	next     *chatwootTurn
	started  bool // ready is closed
	finished bool

	// handedOver is set when a Chatwoot forward took the turn and will end it.
	handedOver bool
}

var chatwootChatTurns = newChatwootTurns(chatwootMaxWaitingTurns, chatwootTurnTimeout)

func newChatwootTurns(maxWaiting int, timeout time.Duration) *chatwootTurns {
	return &chatwootTurns{
		last:    make(map[chatwootTurnKey]*chatwootTurn),
		waiting: make(chan struct{}, maxWaiting),
		timeout: timeout,
	}
}

func (t *chatwootTurns) reserve(device, chat string) *chatwootTurn {
	turn := &chatwootTurn{turns: t, key: chatwootTurnKey{device, chat}, ready: make(chan struct{})}
	t.mu.Lock()
	defer t.mu.Unlock()
	if previous := t.last[turn.key]; previous != nil {
		previous.next = turn
	} else {
		turn.startLocked()
	}
	t.last[turn.key] = turn
	return turn
}

func (turn *chatwootTurn) startLocked() {
	if !turn.started {
		turn.started = true
		close(turn.ready)
	}
}

// start begins the turn although an earlier one is not over. Later messages
// then follow this one instead of waiting for the late one too.
func (turn *chatwootTurn) start() {
	turn.turns.mu.Lock()
	defer turn.turns.mu.Unlock()
	turn.startLocked()
}

// finish ends the turn. The next message of the chat may go once every earlier
// one is over, so a message that is never forwarded does not let it overtake
// the ones before. It is safe to call twice.
func (turn *chatwootTurn) finish() {
	turn.turns.mu.Lock()
	defer turn.turns.mu.Unlock()
	if turn.finished {
		return
	}
	turn.finished = true
	for turn.started && turn.finished {
		if turn.next == nil {
			// Newer turns can exist when this one did not wait for an earlier one.
			if turn.turns.last[turn.key] == turn {
				delete(turn.turns.last, turn.key)
			}
			return
		}
		turn = turn.next
		turn.startLocked()
	}
}

type chatwootTurnContextKey struct{}

func contextWithChatwootTurn(ctx context.Context, turn *chatwootTurn) context.Context {
	return context.WithValue(ctx, chatwootTurnContextKey{}, turn)
}

// startChatwootForward runs a forward once the chat's earlier messages are
// through. Events without a turn, such as receipts, start right away. A forward
// that gets no slot before ctx ends goes to missed instead of run.
func startChatwootForward(ctx context.Context, run func(context.Context), missed func()) {
	turn, _ := ctx.Value(chatwootTurnContextKey{}).(*chatwootTurn)
	if turn == nil {
		if !startMessageTask(ctx, chatwootForwardSlots, chatwootForwardTimeout, run) {
			missed()
		}
		return
	}

	turn.handedOver = true
	startInTurn := func(ctx context.Context) {
		turn.start()
		if !startMessageTask(ctx, chatwootForwardSlots, chatwootForwardTimeout, func(ctx context.Context) {
			defer turn.finish()
			run(ctx)
		}) {
			defer turn.finish()
			missed()
		}
	}
	select {
	case <-turn.ready:
		startInTurn(ctx)
		return
	default:
	}
	select {
	case turn.turns.waiting <- struct{}{}:
	default:
		startInTurn(ctx)
		return
	}
	// Wait outside the forward slots, or waiting messages could occupy all of
	// them. The caller's context ends with the webhook delivery.
	ctx = context.WithoutCancel(ctx)
	incomingMessageTasks.Go(func() {
		// Kept until the forward has its slot, so the bound covers that wait too.
		defer func() { <-turn.turns.waiting }()
		timer := time.NewTimer(turn.turns.timeout)
		defer timer.Stop()
		select {
		case <-turn.ready:
		case <-timer.C:
			logrus.Warnf("Chatwoot: an earlier message of the chat is still being forwarded after %s, not waiting for it", turn.turns.timeout)
		}
		// A forward without a turn waits for a slot as long as its webhook task.
		admission, cancel := context.WithTimeout(ctx, MessageWebhookTimeout)
		defer cancel()
		startInTurn(admission)
	})
}
