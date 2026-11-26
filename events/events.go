package events

import (
	"log"
	"sync"
	"time"

	"github.com/emersion/hydroxide/protonmail"
)

const pollInterval = 30 * time.Second

type Receiver struct {
	c *protonmail.Client

	locker   sync.Mutex
	channels map[chan<- *protonmail.Event]<-chan struct{}

	poll chan struct{}
	stop chan struct{}
}

func (r *Receiver) receiveEvents() {
	t := time.NewTicker(pollInterval)
	defer t.Stop()

	var last string
	for {
		select {
		case <-r.stop:
			return
		case <-r.c.Context.Done():
			return
		default:
		}
		event, err := r.c.GetEvent(last)
		if err != nil {
			if r.c.Context.Err() == nil {
				log.Println("cannot receive event:", err)
			}
		} else {
			last = event.ID
			r.locker.Lock()
			for ch, done := range r.channels {
				select {
				case ch <- event:
				case <-done:
				case <-r.c.Context.Done():
				}
			}
			r.locker.Unlock()
		}
		select {
		case <-t.C:
		case <-r.poll:
		case <-r.stop:
			return
		case <-r.c.Context.Done():
			return
		}
	}
}

func (r *Receiver) Poll() {
	select {
	case r.poll <- struct{}{}:
	default:
	}
}

type Manager struct {
	receivers map[*protonmail.Client]*Receiver
	locker    sync.Mutex
}

func NewManager() *Manager {
	return &Manager{
		receivers: make(map[*protonmail.Client]*Receiver),
	}
}

func (m *Manager) Register(c *protonmail.Client, ch chan<- *protonmail.Event, done <-chan struct{}) *Receiver {
	m.locker.Lock()
	defer m.locker.Unlock()

	r, ok := m.receivers[c]
	if ok {
		r.locker.Lock()
		r.channels[ch] = done
		r.locker.Unlock()
	} else {
		r = &Receiver{
			c:        c,
			channels: map[chan<- *protonmail.Event]<-chan struct{}{ch: done},
			poll:     make(chan struct{}, 1),
			stop:     make(chan struct{}),
		}
		m.receivers[c] = r
		go r.receiveEvents()
	}

	go func() {
		select {
		case <-done:
		case <-c.Context.Done():
		}
		r.locker.Lock()
		delete(r.channels, ch)
		close(ch)
		r.locker.Unlock()

		m.locker.Lock()
		defer m.locker.Unlock()
		r.locker.Lock()
		defer r.locker.Unlock()
		if len(r.channels) == 0 && m.receivers[c] == r {
			delete(m.receivers, c)
			close(r.stop)
		}
	}()

	return r
}
