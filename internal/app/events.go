package app

import "sync"

// Event is one item of a PR's event stream.
type Event struct {
	Seq  int64  `json:"seq"`
	Type string `json:"type"`
	Data any    `json:"data,omitempty"`
}

// hub fans events out to a PR's subscribers. A subscriber that can't keep up
// is dropped (its channel closed); the browser reconnects and re-fetches.
//
// State that events describe (the streaming message) is changed inside
// update, under the hub's lock, so read can take a snapshot that matches a
// sequence number exactly.
type hub struct {
	mu   sync.Mutex
	seq  int64
	next int
	subs map[int]chan Event
}

func newHub() *hub { return &hub{subs: map[int]chan Event{}} }

func (h *hub) publish(typ string, data any) {
	h.update(func() (string, any) { return typ, data })
}

// update applies a change and publishes the event describing it atomically.
func (h *hub) update(change func() (typ string, data any)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	typ, data := change()
	h.seq++
	ev := Event{Seq: h.seq, Type: typ, Data: data}
	for id, ch := range h.subs {
		select {
		case ch <- ev:
		default:
			close(ch)
			delete(h.subs, id)
		}
	}
}

// read runs f with no event in flight and returns the last published seq.
func (h *hub) read(f func()) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	f()
	return h.seq
}

func (h *hub) subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

func (h *hub) subscribe() (<-chan Event, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.next++
	id := h.next
	ch := make(chan Event, 512)
	h.subs[id] = ch
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if c, ok := h.subs[id]; ok {
			close(c)
			delete(h.subs, id)
		}
	}
}
