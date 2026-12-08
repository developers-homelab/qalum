package foundation

import (
	"context"
	"reflect"
	"slices"
	"sync"
)

// EventBus is a typed, concurrency-safe in-process domain event bus that keeps
// Qalum's bounded contexts decoupled along a strict acyclic DAG.
type EventBus struct {
	mu       sync.RWMutex
	nextID   uint64
	handlers map[reflect.Type][]eventSub
}

type eventSub struct {
	id uint64
	fn func(context.Context, any)
}

// NewEventBus constructs an empty EventBus.
func NewEventBus() *EventBus {
	return &EventBus{
		handlers: map[reflect.Type][]eventSub{},
	}
}

// Subscribe registers fn to receive all events of concrete type E published on
// bus and returns an idempotent unsubscribe function.
func Subscribe[E any](bus *EventBus, fn func(context.Context, E)) func() {
	if bus == nil || fn == nil {
		return func() {}
	}
	t := reflect.TypeFor[E]()
	wrapped := func(ctx context.Context, raw any) {
		if ev, ok := raw.(E); ok {
			fn(ctx, ev)
		}
	}
	bus.mu.Lock()
	bus.nextID++
	id := bus.nextID
	bus.handlers[t] = append(bus.handlers[t], eventSub{id: id, fn: wrapped})
	bus.mu.Unlock()
	return func() {
		bus.mu.Lock()
		defer bus.mu.Unlock()
		list := bus.handlers[t]
		for i, sub := range list {
			if sub.id == id {
				bus.handlers[t] = append(list[:i], list[i+1:]...)
				return
			}
		}
	}
}

// Publish synchronously dispatches event to all subscribers registered for E.
func Publish[E any](bus *EventBus, ctx context.Context, event E) {
	if bus == nil {
		return
	}
	t := reflect.TypeFor[E]()
	bus.mu.RLock()
	list := slices.Clone(bus.handlers[t])
	bus.mu.RUnlock()
	for _, sub := range list {
		sub.fn(ctx, event)
	}
}
