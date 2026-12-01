package order_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Abhishek30007/swish_project/internal/order"
)

func TestStatus_IsValidAndCanTransition(t *testing.T) {
	t.Parallel()

	validCases := []struct {
		status order.Status
		valid  bool
	}{
		{order.StatusPending, true},
		{order.StatusConfirmed, true},
		{order.StatusShipped, true},
		{order.StatusDelivered, true},
		{order.StatusCancelled, true},
		{order.Status(""), false},
		{order.Status("unknown"), false},
		{order.Status("PENDING"), false},
	}

	for _, tc := range validCases {
		if got := tc.status.IsValid(); got != tc.valid {
			t.Errorf("Status(%q).IsValid() = %v, want %v", tc.status, got, tc.valid)
		}
	}

	transitionCases := []struct {
		name string
		from order.Status
		to   order.Status
		want bool
	}{
		{"pending to pending (idempotent)", order.StatusPending, order.StatusPending, true},
		{"pending to confirmed", order.StatusPending, order.StatusConfirmed, true},
		{"pending to cancelled", order.StatusPending, order.StatusCancelled, true},
		{"pending to shipped (disallowed)", order.StatusPending, order.StatusShipped, false},
		{"pending to delivered (disallowed)", order.StatusPending, order.StatusDelivered, false},

		{"confirmed to confirmed (idempotent)", order.StatusConfirmed, order.StatusConfirmed, true},
		{"confirmed to shipped", order.StatusConfirmed, order.StatusShipped, true},
		{"confirmed to cancelled", order.StatusConfirmed, order.StatusCancelled, true},
		{"confirmed to pending (disallowed)", order.StatusConfirmed, order.StatusPending, false},

		{"shipped to shipped (idempotent)", order.StatusShipped, order.StatusShipped, true},
		{"shipped to delivered", order.StatusShipped, order.StatusDelivered, true},
		{"shipped to cancelled (disallowed)", order.StatusShipped, order.StatusCancelled, false},

		{"delivered to delivered (idempotent)", order.StatusDelivered, order.StatusDelivered, true},
		{"delivered to cancelled (terminal)", order.StatusDelivered, order.StatusCancelled, false},

		{"cancelled to cancelled (idempotent)", order.StatusCancelled, order.StatusCancelled, true},
		{"cancelled to confirmed (terminal)", order.StatusCancelled, order.StatusConfirmed, false},

		{"invalid source", order.Status("bogus"), order.StatusConfirmed, false},
		{"invalid target", order.StatusPending, order.Status("bogus"), false},
	}

	for _, tc := range transitionCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := order.CanTransition(tc.from, tc.to); got != tc.want {
				t.Errorf("CanTransition(%q, %q) = %v, want %v", tc.from, tc.to, got, tc.want)
			}
		})
	}
}

func TestMemoryStore_Get(t *testing.T) {
	t.Parallel()

	fixed := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	store := order.NewMemoryStoreWithClock([]order.Order{
		{ID: "ord-1", CustomerID: "cust-1", Status: order.StatusPending, UpdatedAt: fixed},
		{ID: "   ", CustomerID: "cust-x", Status: order.StatusPending},
	}, func() time.Time { return fixed })

	got, err := store.Get(context.Background(), "ord-1")
	if err != nil {
		t.Fatalf("Get(ord-1) unexpected error: %v", err)
	}
	if got.ID != "ord-1" || got.CustomerID != "cust-1" || got.Status != order.StatusPending {
		t.Fatalf("Get(ord-1) = %+v, want ord-1/cust-1/pending", got)
	}

	// Mutating the returned struct must not mutate store state.
	got.Status = order.StatusCancelled
	got.CustomerID = "attacker"

	after, err := store.Get(context.Background(), "ord-1")
	if err != nil {
		t.Fatalf("Get(ord-1) second call failed: %v", err)
	}
	if after.Status != order.StatusPending || after.CustomerID != "cust-1" {
		t.Fatalf("store state leaked mutation: got %+v", after)
	}

	errCases := []struct {
		name    string
		orderID string
		wantErr error
	}{
		{"missing order", "ord-404", order.ErrOrderNotFound},
		{"empty order id", "", order.ErrInvalidInput},
		{"whitespace order id", "   ", order.ErrInvalidInput},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := store.Get(context.Background(), tc.orderID)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Get(%q) error = %v, want %v", tc.orderID, err, tc.wantErr)
			}
		})
	}
}

func TestMemoryStore_UpdateStatus_Ownership(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(5 * time.Minute)

	tests := []struct {
		name       string
		seed       []order.Order
		orderID    string
		customerID string
		nextStatus order.Status
		wantErr    error
		wantStatus order.Status
	}{
		{
			name:       "owner cancels pending order",
			seed:       []order.Order{{ID: "ord-1", CustomerID: "cust-alice", Status: order.StatusPending, UpdatedAt: t0}},
			orderID:    "ord-1",
			customerID: "cust-alice",
			nextStatus: order.StatusCancelled,
			wantErr:    nil,
			wantStatus: order.StatusCancelled,
		},
		{
			name:       "different customer rejected (Meera regression)",
			seed:       []order.Order{{ID: "ord-1", CustomerID: "cust-alice", Status: order.StatusPending, UpdatedAt: t0}},
			orderID:    "ord-1",
			customerID: "cust-mallory",
			nextStatus: order.StatusCancelled,
			wantErr:    order.ErrUnauthorized,
			wantStatus: order.StatusPending,
		},
		{
			name:       "empty customer_id rejected",
			seed:       []order.Order{{ID: "ord-1", CustomerID: "cust-alice", Status: order.StatusPending, UpdatedAt: t0}},
			orderID:    "ord-1",
			customerID: "",
			nextStatus: order.StatusCancelled,
			wantErr:    order.ErrInvalidInput,
			wantStatus: order.StatusPending,
		},
		{
			name:       "whitespace customer_id rejected",
			seed:       []order.Order{{ID: "ord-1", CustomerID: "cust-alice", Status: order.StatusPending, UpdatedAt: t0}},
			orderID:    "ord-1",
			customerID: "   ",
			nextStatus: order.StatusCancelled,
			wantErr:    order.ErrInvalidInput,
			wantStatus: order.StatusPending,
		},
		{
			name:       "stored empty owner never matches",
			seed:       []order.Order{{ID: "ord-orphan", CustomerID: "", Status: order.StatusPending, UpdatedAt: t0}},
			orderID:    "ord-orphan",
			customerID: "cust-mallory",
			nextStatus: order.StatusCancelled,
			wantErr:    order.ErrUnauthorized,
			wantStatus: order.StatusPending,
		},
		{
			name:       "unknown order returns not found",
			seed:       []order.Order{{ID: "ord-1", CustomerID: "cust-alice", Status: order.StatusPending, UpdatedAt: t0}},
			orderID:    "ord-missing",
			customerID: "cust-alice",
			nextStatus: order.StatusCancelled,
			wantErr:    order.ErrOrderNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := order.NewMemoryStoreWithClock(tc.seed, func() time.Time { return t1 })

			updated, err := store.UpdateStatus(context.Background(), tc.orderID, tc.customerID, tc.nextStatus)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("UpdateStatus error = %v, want %v", err, tc.wantErr)
				}
				if tc.wantStatus != "" {
					curr, getErr := store.Get(context.Background(), tc.orderID)
					if getErr != nil {
						t.Fatalf("Get after failed update error = %v", getErr)
					}
					if curr.Status != tc.wantStatus {
						t.Fatalf("order status mutated on error: got %q, want %q", curr.Status, tc.wantStatus)
					}
				}
				return
			}

			if err != nil {
				t.Fatalf("UpdateStatus unexpected error: %v", err)
			}
			if updated.Status != tc.wantStatus {
				t.Fatalf("updated.Status = %q, want %q", updated.Status, tc.wantStatus)
			}
			if !updated.UpdatedAt.Equal(t1) {
				t.Fatalf("updated.UpdatedAt = %v, want %v", updated.UpdatedAt, t1)
			}
		})
	}
}

func TestMemoryStore_UpdateStatus_Transitions(t *testing.T) {
	t.Parallel()

	store := order.NewMemoryStore([]order.Order{
		{ID: "ord-flow", CustomerID: "cust-1", Status: order.StatusPending},
	})

	ctx := context.Background()

	// Invalid status string
	if _, err := store.UpdateStatus(ctx, "ord-flow", "cust-1", order.Status("bogus")); !errors.Is(err, order.ErrInvalidStatus) {
		t.Fatalf("expected ErrInvalidStatus, got %v", err)
	}

	// Valid progression: pending -> confirmed -> shipped -> delivered
	steps := []order.Status{
		order.StatusConfirmed,
		order.StatusConfirmed, // idempotent
		order.StatusShipped,
		order.StatusDelivered,
	}
	for _, s := range steps {
		got, err := store.UpdateStatus(ctx, "ord-flow", "cust-1", s)
		if err != nil {
			t.Fatalf("UpdateStatus(%q) failed: %v", s, err)
		}
		if got.Status != s {
			t.Fatalf("got status %q, want %q", got.Status, s)
		}
	}

	// Terminal state cannot transition to cancelled
	if _, err := store.UpdateStatus(ctx, "ord-flow", "cust-1", order.StatusCancelled); !errors.Is(err, order.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition from delivered->cancelled, got %v", err)
	}
}

func TestMemoryStore_ContextCanceled(t *testing.T) {
	t.Parallel()

	store := order.NewMemoryStore(order.DefaultSeedOrders())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := store.Get(ctx, "ord-1001"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Get with canceled context error = %v, want context.Canceled", err)
	}
	if _, err := store.UpdateStatus(ctx, "ord-1001", "cust-alice", order.StatusCancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("UpdateStatus with canceled context error = %v, want context.Canceled", err)
	}
}

func TestMemoryStore_ConcurrentAccess(t *testing.T) {
	t.Parallel()

	store := order.NewMemoryStore([]order.Order{
		{ID: "ord-race", CustomerID: "cust-owner", Status: order.StatusPending},
	})

	const workers = 50
	const iterations = 50

	var wg sync.WaitGroup
	ctx := context.Background()

	// 1. Concurrent readers
	for i := 0; i < workers/2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				o, err := store.Get(ctx, "ord-race")
				if err != nil {
					t.Errorf("concurrent Get error: %v", err)
					return
				}
				if !o.Status.IsValid() {
					t.Errorf("observed invalid status %q", o.Status)
					return
				}
			}
		}()
	}

	// 2. Concurrent unauthorized attackers (must NEVER succeed)
	for i := 0; i < workers/4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				_, err := store.UpdateStatus(ctx, "ord-race", "cust-attacker", order.StatusCancelled)
				if !errors.Is(err, order.ErrUnauthorized) {
					t.Errorf("attacker got error %v, want ErrUnauthorized", err)
					return
				}
			}
		}()
	}

	// 3. Concurrent authorized owner progression attempts
	for i := 0; i < workers/4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses := []order.Status{order.StatusConfirmed, order.StatusShipped, order.StatusDelivered}
			for j := 0; j < iterations; j++ {
				target := statuses[j%len(statuses)]
				_, err := store.UpdateStatus(ctx, "ord-race", "cust-owner", target)
				if err != nil && !errors.Is(err, order.ErrInvalidTransition) {
					t.Errorf("owner got unexpected error %v", err)
					return
				}
			}
		}()
	}

	wg.Wait()

	finalOrder, err := store.Get(ctx, "ord-race")
	if err != nil {
		t.Fatalf("final Get failed: %v", err)
	}
	if finalOrder.Status == order.StatusCancelled {
		t.Fatalf("unauthorized cancellation slipped through under concurrency!")
	}
}
