// Package eventbus carries notifications between features without making them
// import each other. The application forwards every event to the frontend.
package eventbus

import "sync"

// Event is a named notification with a payload serialisable to JSON.
type Event struct {
	Name    string
	Payload any
}

// Handler receives the events it subscribed to.
type Handler func(event Event)

// Bus delivers published events synchronously to their subscribers.
type Bus struct {
	mutex          sync.RWMutex
	handlersByName map[string][]Handler
	catchAll       []Handler
}

// New returns an empty bus.
func New() *Bus {
	return &Bus{handlersByName: map[string][]Handler{}}
}

// Publisher is the part of the bus a feature needs to emit events.
type Publisher interface {
	Publish(name string, payload any)
}

// Publish delivers the event to the handlers of its name, then to the
// handlers subscribed to every event.
func (bus *Bus) Publish(name string, payload any) {
	bus.mutex.RLock()
	handlers := append([]Handler{}, bus.handlersByName[name]...)
	handlers = append(handlers, bus.catchAll...)
	bus.mutex.RUnlock()

	event := Event{Name: name, Payload: payload}
	for _, handler := range handlers {
		handler(event)
	}
}

// Subscribe registers a handler for the events with the given name.
func (bus *Bus) Subscribe(name string, handler Handler) {
	bus.mutex.Lock()
	defer bus.mutex.Unlock()
	bus.handlersByName[name] = append(bus.handlersByName[name], handler)
}

// SubscribeAll registers a handler for every event.
func (bus *Bus) SubscribeAll(handler Handler) {
	bus.mutex.Lock()
	defer bus.mutex.Unlock()
	bus.catchAll = append(bus.catchAll, handler)
}
