package order

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Store defines concurrency-safe persistence operations for orders.
type Store interface {
	Get(ctx context.Context, orderID string) (Order, error)
	UpdateStatus(ctx context.Context, orderID, customerID string, next Status) (Order, error)
}

// MemoryStore is an in-memory, mutex-protected Store implementation.
// It stores and returns Order values (never pointers) so callers cannot
// mutate shared internal state outside the lock.
type MemoryStore struct {
	mu     sync.RWMutex
	orders map[string]Order
	now    func() time.Time
}

// NewMemoryStore creates a MemoryStore pre-populated with copies of seed orders.
func NewMemoryStore(seed []Order) *MemoryStore {
	return NewMemoryStoreWithClock(seed, time.Now)
}

// NewMemoryStoreWithClock creates a MemoryStore using a custom clock function.
func NewMemoryStoreWithClock(seed []Order, now func() time.Time) *MemoryStore {
	if now == nil {
		now = time.Now
	}

	orders := make(map[string]Order, len(seed))
	for _, o := range seed {
		id := strings.TrimSpace(o.ID)
		if id == "" {
			continue
		}
		o.ID = id
		o.CustomerID = strings.TrimSpace(o.CustomerID)
		if o.UpdatedAt.IsZero() {
			o.UpdatedAt = now().UTC()
		}
		orders[id] = o
	}

	return &MemoryStore{
		orders: orders,
		now:    now,
	}
}

// DefaultSeedOrders returns realistic initial orders for local runs and demos.
func DefaultSeedOrders() []Order {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	return []Order{
		{ID: "ord-1001", CustomerID: "cust-alice", Status: StatusPending, UpdatedAt: base},
		{ID: "ord-1002", CustomerID: "cust-bob", Status: StatusConfirmed, UpdatedAt: base},
		{ID: "ord-1003", CustomerID: "cust-alice", Status: StatusShipped, UpdatedAt: base},
		{ID: "ord-1004", CustomerID: "cust-carol", Status: StatusDelivered, UpdatedAt: base},
	}
}

// Get returns a value copy of the order identified by orderID.
func (s *MemoryStore) Get(ctx context.Context, orderID string) (Order, error) {
	if err := ctx.Err(); err != nil {
		return Order{}, fmt.Errorf("get order %q: %w", orderID, err)
	}

	id := strings.TrimSpace(orderID)
	if id == "" {
		return Order{}, fmt.Errorf("get order: %w: order_id is required", ErrInvalidInput)
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	o, ok := s.orders[id]
	if !ok {
		return Order{}, fmt.Errorf("get order %q: %w", id, ErrOrderNotFound)
	}
	return o, nil
}

// UpdateStatus atomically verifies order ownership and state transition validity
// before updating the order's status.
func (s *MemoryStore) UpdateStatus(ctx context.Context, orderID, customerID string, next Status) (Order, error) {
	if err := ctx.Err(); err != nil {
		return Order{}, fmt.Errorf("update order %q: %w", orderID, err)
	}

	id := strings.TrimSpace(orderID)
	if id == "" {
		return Order{}, fmt.Errorf("update order: %w: order_id is required", ErrInvalidInput)
	}

	actor := strings.TrimSpace(customerID)
	if actor == "" {
		return Order{}, fmt.Errorf("update order %q: %w: customer_id is required", id, ErrInvalidInput)
	}

	if !next.IsValid() {
		return Order{}, fmt.Errorf("update order %q to %q: %w", id, next, ErrInvalidStatus)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	o, ok := s.orders[id]
	if !ok {
		return Order{}, fmt.Errorf("update order %q: %w", id, ErrOrderNotFound)
	}

	// Reject empty stored owners too so a malformed record can never match.
	if o.CustomerID == "" || o.CustomerID != actor {
		return Order{}, fmt.Errorf("update order %q: %w", id, ErrUnauthorized)
	}

	if !CanTransition(o.Status, next) {
		return Order{}, fmt.Errorf("update order %q from %q to %q: %w", id, o.Status, next, ErrInvalidTransition)
	}

	o.Status = next
	o.UpdatedAt = s.now().UTC()
	s.orders[id] = o
	return o, nil
}
