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
// delivered them, and the forward waits until the previous turn of its chat is
// over. Other chats are not affected.

const (
	chatwootForwardTimeout = 30 * time.Second
	// chatwootTurnTimeout releases a message whose predecessor takes too long.
	chatwootTurnTimeout = 30 * time.Second
	// chatwootMaxWaitingTurns bounds the waiting forwards of all chats. Past
	// it a message is forwarded without waiting.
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
	turns    *chatwootTurns
	key      chatwootTurnKey
	previous <-chan struct{} // nil when the chat had no unfinished turn
	done     chan struct{}
	end      sync.Once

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
	turn := &chatwootTurn{turns: t, key: chatwootTurnKey{device, chat}, done: make(chan struct{})}
	t.mu.Lock()
	defer t.mu.Unlock()
	if previous := t.last[turn.key]; previous != nil {
		turn.previous = previous.done
	}
	t.last[turn.key] = turn
	return turn
}

// finish lets the next message of the chat go. It is safe to call twice.
func (turn *chatwootTurn) finish() {
	turn.end.Do(func() {
		turn.turns.mu.Lock()
		if turn.turns.last[turn.key] == turn {
			delete(turn.turns.last, turn.key)
		}
		turn.turns.mu.Unlock()
		close(turn.done)
	})
}

func (turn *chatwootTurn) ready() bool {
	if turn.previous == nil {
		return true
	}
	select {
	case <-turn.previous:
		return true
	default:
		return false
	}
}

type chatwootTurnContextKey struct{}

func contextWithChatwootTurn(ctx context.Context, turn *chatwootTurn) context.Context {
	return context.WithValue(ctx, chatwootTurnContextKey{}, turn)
}

// startChatwootForward runs a forward once the chat's earlier messages are
// through. Events without a turn, such as receipts, start right away.
func startChatwootForward(ctx context.Context, run func(context.Context)) {
	turn, _ := ctx.Value(chatwootTurnContextKey{}).(*chatwootTurn)
	if turn == nil {
		startMessageTask(ctx, chatwootForwardSlots, chatwootForwardTimeout, run)
		return
	}

	turn.handedOver = true
	startInTurn := func(ctx context.Context) {
		if !startMessageTask(ctx, chatwootForwardSlots, chatwootForwardTimeout, func(ctx context.Context) {
			defer turn.finish()
			run(ctx)
		}) {
			turn.finish()
		}
	}
	if turn.ready() {
		startInTurn(ctx)
		return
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
		timer := time.NewTimer(turn.turns.timeout)
		defer timer.Stop()
		select {
		case <-turn.previous:
		case <-timer.C:
			logrus.Warnf("Chatwoot: an earlier message of the chat is still being forwarded after %s, not waiting for it", turn.turns.timeout)
		}
		<-turn.turns.waiting
		startInTurn(ctx)
	})
}
