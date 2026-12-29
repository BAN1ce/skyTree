package mqttclient

import (
	"errors"
	"sort"
	"sync"
)

var errNoPacketIDAvailable = errors.New("no mqtt packet identifier available")

type packetIDs struct {
	mu     sync.Mutex
	free   []uint16
	inUse  [65536]bool
	next   uint16
	active int
}

func newPacketIDs() *packetIDs {
	return &packetIDs{next: 1, free: []uint16{}}
}

func (p *packetIDs) acquire() (uint16, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.free) > 0 {
		id := p.free[0]
		p.free = p.free[1:]
		p.inUse[id] = true
		p.active++
		return id, nil
	}
	if p.active >= 65535 {
		return 0, errNoPacketIDAvailable
	}
	for {
		if p.next == 0 {
			p.next = 1
		}
		id := p.next
		p.next++
		if !p.inUse[id] {
			p.inUse[id] = true
			p.active++
			return id, nil
		}
	}
}

func (p *packetIDs) release(id uint16) {
	if id == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.inUse[id] {
		return
	}
	p.inUse[id] = false
	p.active--
	p.free = append(p.free, id)
	sort.Slice(p.free, func(i, j int) bool { return p.free[i] < p.free[j] })
}
