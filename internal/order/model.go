// Package order defines the core order domain model, state transitions,
// authorization invariants, and concurrency-safe storage primitives.
package order

import (
	"errors"
	"time"
)

// Status represents the lifecycle state of a customer order.
type Status string

const (
	StatusPending   Status = "pending"
	StatusConfirmed Status = "confirmed"
	StatusShipped   Status = "shipped"
	StatusDelivered Status = "delivered"
	StatusCancelled Status = "cancelled"
)

var (
	// ErrOrderNotFound indicates no order exists for the supplied order ID.
	ErrOrderNotFound = errors.New("order not found")
	// ErrUnauthorized indicates the caller's customer_id does not own the order.
	ErrUnauthorized = errors.New("forbidden: customer does not own order")
	// ErrInvalidInput indicates a missing or malformed identifier.
	ErrInvalidInput = errors.New("invalid input")
	// ErrInvalidStatus indicates an unrecognized order status value.
	ErrInvalidStatus = errors.New("invalid order status")
	// ErrInvalidTransition indicates a disallowed status transition.
	ErrInvalidTransition = errors.New("invalid order status transition")
)

var allowedTransitions = map[Status]map[Status]bool{
	StatusPending: {
		StatusConfirmed: true,
		StatusCancelled: true,
	},
	StatusConfirmed: {
		StatusShipped:   true,
		StatusCancelled: true,
	},
	StatusShipped: {
		StatusDelivered: true,
	},
	StatusDelivered: {},
	StatusCancelled: {},
}

// IsValid reports whether s is a supported order status.
func (s Status) IsValid() bool {
	_, ok := allowedTransitions[s]
	return ok
}

// CanTransition reports whether transitioning an order from `from` to `to`
// is valid. Idempotent same-status transitions are allowed for valid statuses.
func CanTransition(from, to Status) bool {
	if !from.IsValid() || !to.IsValid() {
		return false
	}
	if from == to {
		return true
	}
	return allowedTransitions[from][to]
}

// Order captures the current state and ownership of a Swish order.
type Order struct {
	ID         string
	CustomerID string
	Status     Status
	UpdatedAt  time.Time
}
