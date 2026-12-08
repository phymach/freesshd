// Package sessions keeps the registry of online connections.
package sessions

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Info describes an online connection.
type Info struct {
	ID         uint64
	Protocol   string // "SSH" | "Telnet"
	User       string
	RemoteAddr string
	Since      time.Time
	Services   []string // "shell","sftp","scp","exec","tunnel"
}

type entry struct {
	info   Info
	closer func()
}

// Registry is safe for concurrent use.
type Registry struct {
	mu   sync.RWMutex
	m    map[uint64]*entry
	next atomic.Uint64
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{m: map[uint64]*entry{}}
}

// Add registers a connection and returns its ID. closer is called by Close.
func (r *Registry) Add(protocol, remote string, closer func()) uint64 {
	id := r.next.Add(1)
	r.mu.Lock()
	r.m[id] = &entry{info: Info{ID: id, Protocol: protocol, RemoteAddr: remote, Since: time.Now()}, closer: closer}
	r.mu.Unlock()
	return id
}

// SetUser records the logged-in user of a connection.
func (r *Registry) SetUser(id uint64, user string) {
	r.mu.Lock()
	if e, ok := r.m[id]; ok {
		e.info.User = user
	}
	r.mu.Unlock()
}

// AddService records a service used by a connection (deduplicated).
func (r *Registry) AddService(id uint64, svc string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.m[id]
	if !ok {
		return
	}
	for _, s := range e.info.Services {
		if s == svc {
			return
		}
	}
	e.info.Services = append(e.info.Services, svc)
}

// Remove unregisters a connection.
func (r *Registry) Remove(id uint64) {
	r.mu.Lock()
	delete(r.m, id)
	r.mu.Unlock()
}

// Count returns the number of connections of protocol.
func (r *Registry) Count(protocol string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := 0
	for _, e := range r.m {
		if e.info.Protocol == protocol {
			n++
		}
	}
	return n
}

// List returns copies of all entries sorted by ID.
func (r *Registry) List() []Info {
	r.mu.RLock()
	out := make([]Info, 0, len(r.m))
	for _, e := range r.m {
		i := e.info
		i.Services = append([]string{}, e.info.Services...)
		out = append(out, i)
	}
	r.mu.RUnlock()
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// Close calls the closer of connection id outside the lock. It returns false
// if id is unknown.
func (r *Registry) Close(id uint64) bool {
	r.mu.RLock()
	e, ok := r.m[id]
	r.mu.RUnlock()
	if !ok {
		return false
	}
	if e.closer != nil {
		e.closer()
	}
	return true
}

// CloseAll closes every connection of protocol.
func (r *Registry) CloseAll(protocol string) {
	r.mu.RLock()
	var cs []func()
	for _, e := range r.m {
		if e.info.Protocol == protocol && e.closer != nil {
			cs = append(cs, e.closer)
		}
	}
	r.mu.RUnlock()
	for _, c := range cs {
		c()
	}
}
