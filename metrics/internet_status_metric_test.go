package metrics

import (
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

var errTimeout = errors.New("i/o timeout")

// round is one probe step: home result and whether control hosts answer.
type round struct {
	home, control bool
}

func newTestMetric(retries int, rounds []round, i *int, notified *[]bool) *InternetStatusMetric {
	m := &InternetStatusMetric{
		name:         "test",
		retries:      retries,
		controlHosts: []string{"a", "b"},
		lastStatus:   InternetStatus{status: true},
	}
	m.pingHome = func() InternetStatus {
		r := rounds[*i]
		if r.home {
			return NewInternetStatus(true, nil)
		}
		return NewInternetStatus(false, errTimeout)
	}
	m.pingControl = func(host string) error {
		// Only host "b" matters, to prove one answering control host is enough.
		if host == "b" && rounds[*i].control {
			return nil
		}
		return errTimeout
	}
	m.notify = func(up bool) { *notified = append(*notified, up) }
	m.tgChatId = 1
	return m
}

func TestStep(t *testing.T) {
	down := round{home: false, control: true}
	frozen := round{home: false, control: false}
	up := round{home: true, control: true}

	tests := []struct {
		name     string
		rounds   []round
		wantUp   bool
		wantNote []bool // confirmed status transitions = Notify calls, in order
	}{
		{"healthy", []round{up, up, up}, true, nil},
		{"real outage after retries", []round{down, down, down}, false, []bool{false}},
		{"short blip below retries", []round{down, down, up}, true, nil},
		{"probe network down is ignored", []round{frozen, frozen, frozen, frozen}, true, nil},
		{"inconclusive round resets retries", []round{down, down, frozen, down, down}, true, nil},
		{"outage confirmed after probe network recovers", []round{frozen, down, down, down}, false, []bool{false}},
		{"recovery", []round{down, down, down, up}, true, []bool{false, true}},
		{"stays down while frozen", []round{down, down, down, frozen, frozen}, false, []bool{false}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idx := 0
			var notified []bool
			m := newTestMetric(2, tt.rounds, &idx, &notified)
			var got []bool
			prev := m.lastStatus.IsUp()
			for idx = 0; idx < len(tt.rounds); idx++ {
				m.step()
				if s := m.lastStatus.IsUp(); s != prev {
					got = append(got, s)
					prev = s
				}
			}
			if m.lastStatus.IsUp() != tt.wantUp {
				t.Fatalf("status up = %v, want %v", m.lastStatus.IsUp(), tt.wantUp)
			}
			if !equalBools(got, tt.wantNote) {
				t.Fatalf("transitions = %v, want %v", got, tt.wantNote)
			}
			if !equalBools(notified, tt.wantNote) {
				t.Fatalf("Notify calls = %v, want %v", notified, tt.wantNote)
			}
		})
	}
}

func TestStepNoChatNoNotify(t *testing.T) {
	idx := 0
	var notified []bool
	rounds := []round{{false, true}, {false, true}, {false, true}}
	m := newTestMetric(2, rounds, &idx, &notified)
	m.tgChatId = 0
	for idx = 0; idx < len(rounds); idx++ {
		m.step()
	}
	if m.lastStatus.IsUp() || len(notified) != 0 {
		t.Fatalf("up=%v notified=%v, want down and no Notify", m.lastStatus.IsUp(), notified)
	}
}

func TestPingControlHostTcp(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())

	m := &InternetStatusMetric{name: "test", method: "tcp", timeout: time.Second, controlPort: port}
	if err := m.pingControlHost("127.0.0.1"); err != nil {
		t.Fatalf("open port: %v", err)
	}

	l.Close()
	if err := m.pingControlHost("127.0.0.1"); err == nil {
		t.Fatal("closed port: want error")
	}
}

func equalBools(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestNotifier(t *testing.T) {
	oldMin, oldMax := notifyBackoffMin, notifyBackoffMax
	t.Cleanup(func() { notifyBackoffMin, notifyBackoffMax = oldMin, oldMax })
	notifyBackoffMin, notifyBackoffMax = time.Millisecond, 5*time.Millisecond

	tests := []struct {
		name     string
		fails    int // sends that fail before the first success; -1 = always fail
		events   []bool
		waits    []int // send attempts to wait for after each event
		wantSent []bool
	}{
		{"down then up delivered", 0, []bool{false, true}, []int{1, 1}, []bool{false, true}},
		{"down retried until delivered", 3, []bool{false}, []int{4}, []bool{false}},
		{"undelivered down then up sends nothing", -1, []bool{false, true}, []int{2, 0}, nil},
		{"up without down sends nothing", 0, []bool{true}, []int{0}, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			var sent []bool
			attempts := 0
			attempt := make(chan bool, 100) // true when the attempt succeeded
			send := func(up bool) error {
				mu.Lock()
				defer mu.Unlock()
				attempts++
				ok := tt.fails >= 0 && attempts > tt.fails
				attempt <- ok
				if !ok {
					return errTimeout
				}
				sent = append(sent, up)
				return nil
			}

			n := newNotifier(send, func(string, ...any) {})
			stop := make(chan struct{})
			done := make(chan struct{})
			// Wait for Run to exit so the backoff vars can be restored safely.
			defer func() { close(stop); <-done }()
			go func() { n.Run(stop); close(done) }()

			wait := func(count int) {
				for i := 0; i < count; i++ {
					select {
					case <-attempt:
					case <-time.After(5 * time.Second):
						t.Fatal("timed out waiting for send attempt")
					}
				}
			}

			for i, e := range tt.events {
				n.Notify(e)
				wait(tt.waits[i])
			}

			// Bounded wait to assert nothing else is sent.
			time.Sleep(30 * time.Millisecond)

			mu.Lock()
			defer mu.Unlock()
			if !equalBools(sent, tt.wantSent) {
				t.Fatalf("sent = %v, want %v", sent, tt.wantSent)
			}
		})
	}
}
