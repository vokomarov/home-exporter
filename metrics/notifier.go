package metrics

import (
	"sync"
	"time"
)

// Vars so tests can shorten them.
var (
	notifyBackoffMin = 5 * time.Second
	notifyBackoffMax = 5 * time.Minute
)

// notifier delivers the latest confirmed status, retrying until delivered.
// It only sends when the wanted status differs from the last delivered one,
// so an undelivered DOWN followed by UP sends nothing, and UP is sent only after a delivered DOWN.
type notifier struct {
	mu        sync.Mutex
	wanted    bool
	delivered bool
	wake      chan struct{}
	send      func(up bool) error
	log       func(format string, a ...any)
}

func newNotifier(send func(up bool) error, log func(format string, a ...any)) *notifier {
	return &notifier{wanted: true, delivered: true, wake: make(chan struct{}, 1), send: send, log: log}
}

func (n *notifier) Notify(up bool) {
	n.mu.Lock()
	n.wanted = up
	n.mu.Unlock()

	select {
	case n.wake <- struct{}{}:
	default:
	}
}

func (n *notifier) Run(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-n.wake:
		}

		backoff := notifyBackoffMin
		for {
			n.mu.Lock()
			up, done := n.wanted, n.wanted == n.delivered
			n.mu.Unlock()
			if done {
				break
			}

			if err := n.send(up); err == nil {
				n.mu.Lock()
				n.delivered = up
				n.mu.Unlock()
				continue
			} else {
				n.log("Unable to send telegram bot message, retry in %s: %v", backoff, err)
			}

			select {
			case <-stop:
				return
			case <-n.wake:
			case <-time.After(backoff):
			}
			if backoff *= 2; backoff > notifyBackoffMax {
				backoff = notifyBackoffMax
			}
		}
	}
}
