package manyrun

import "sync"

// The most databases that run at once: of one server, and of every one.
const (
	PerServer = 4
	InAll     = 16
)

// Gate holds every run of the app to its limits together, so two runs on one server share its few. The zero value is
// open.
type Gate struct {
	mu      sync.Mutex
	servers map[string]int
	all     int
	// left is closed when a database leaves, and made again.
	left chan struct{}
}

// enter takes a place on server, where it has one free.
func (g *Gate) enter(server string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.all == InAll || g.servers[server] == PerServer {
		return false
	}
	if g.servers == nil {
		g.servers = make(map[string]int)
	}
	g.all++
	g.servers[server]++
	return true
}

func (g *Gate) leave(server string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.all--
	if g.servers[server]--; g.servers[server] == 0 {
		delete(g.servers, server)
	}
	if g.left != nil {
		close(g.left)
		g.left = nil
	}
}

// next is closed when a database next leaves.
func (g *Gate) next() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.left == nil {
		g.left = make(chan struct{})
	}
	return g.left
}
