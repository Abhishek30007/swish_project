package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Abhishek30007/swish_project/internal/api"
	"github.com/Abhishek30007/swish_project/internal/order"
)

func newTestLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func TestHealthz(t *testing.T) {
	t.Parallel()

	srv := api.NewServer(order.NewMemoryStore(nil), newTestLogger())
	handler := srv.Handler()

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", rec.Code)
	}

	srv.SetReady(false)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec2.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /healthz when not ready = %d, want 503", rec2.Code)
	}
}

func TestGetOrder(t *testing.T) {
	t.Parallel()

	fixed := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
	store := order.NewMemoryStoreWithClock([]order.Order{
		{ID: "ord-1001", CustomerID: "cust-alice", Status: order.StatusPending, UpdatedAt: fixed},
	}, func() time.Time { return fixed })
	handler := api.NewServer(store, newTestLogger()).Handler()

	t.Run("found omits customer_id", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/orders/ord-1001", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("X-Request-Id") == "" {
			t.Fatalf("expected X-Request-Id response header")
		}
		if strings.Contains(rec.Body.String(), "cust-alice") || strings.Contains(rec.Body.String(), "customer_id") {
			t.Fatalf("GET response leaked customer_id: %s", rec.Body.String())
		}

		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if body["order_id"] != "ord-1001" || body["status"] != "pending" {
			t.Fatalf("unexpected body: %v", body)
		}
	})

	t.Run("not found", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/orders/ord-missing", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("whitespace order id", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/orders/%20%20", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
}

func TestPostOrderStatus_Table(t *testing.T) {
	t.Parallel()

	fixed := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		orderID     string
		contentType string
		body        string
		wantCode    int
		notContain  string
	}{
		{
			name:        "owner updates pending to confirmed",
			orderID:     "ord-1001",
			contentType: "application/json",
			body:        `{"customer_id":"cust-alice","status":"confirmed"}`,
			wantCode:    http.StatusOK,
		},
		{
			name:        "owner updates with charset content-type",
			orderID:     "ord-1001",
			contentType: "application/json; charset=utf-8",
			body:        `{"customer_id":"cust-alice","status":"cancelled"}`,
			wantCode:    http.StatusOK,
		},
		{
			name:        "wrong customer rejected 403 without leaking owner or status",
			orderID:     "ord-1001",
			contentType: "application/json",
			body:        `{"customer_id":"cust-bob","status":"cancelled"}`,
			wantCode:    http.StatusForbidden,
			notContain:  "cust-alice",
		},
		{
			name:        "missing customer_id rejected 400",
			orderID:     "ord-1001",
			contentType: "application/json",
			body:        `{"status":"cancelled"}`,
			wantCode:    http.StatusBadRequest,
		},
		{
			name:        "unknown json field rejected 400",
			orderID:     "ord-1001",
			contentType: "application/json",
			body:        `{"customer_id":"cust-alice","status":"cancelled","admin":true}`,
			wantCode:    http.StatusBadRequest,
		},
		{
			name:        "malformed json rejected 400",
			orderID:     "ord-1001",
			contentType: "application/json",
			body:        `{"customer_id":`,
			wantCode:    http.StatusBadRequest,
		},
		{
			name:        "trailing json rejected 400",
			orderID:     "ord-1001",
			contentType: "application/json",
			body:        `{"customer_id":"cust-alice","status":"cancelled"}{"extra":1}`,
			wantCode:    http.StatusBadRequest,
		},
		{
			name:        "invalid status enum rejected 400",
			orderID:     "ord-1001",
			contentType: "application/json",
			body:        `{"customer_id":"cust-alice","status":"exploded"}`,
			wantCode:    http.StatusBadRequest,
		},
		{
			name:        "unknown order rejected 404",
			orderID:     "ord-9999",
			contentType: "application/json",
			body:        `{"customer_id":"cust-alice","status":"cancelled"}`,
			wantCode:    http.StatusNotFound,
		},
		{
			name:        "invalid state transition rejected 409",
			orderID:     "ord-1004",
			contentType: "application/json",
			body:        `{"customer_id":"cust-carol","status":"cancelled"}`,
			wantCode:    http.StatusConflict,
		},
		{
			name:        "non-json content-type rejected 415",
			orderID:     "ord-1001",
			contentType: "text/plain",
			body:        `{"customer_id":"cust-alice","status":"cancelled"}`,
			wantCode:    http.StatusUnsupportedMediaType,
		},
		{
			name:        "oversized payload rejected 413",
			orderID:     "ord-1001",
			contentType: "application/json",
			body:        `{"customer_id":"` + strings.Repeat("a", 70<<10) + `","status":"cancelled"}`,
			wantCode:    http.StatusRequestEntityTooLarge,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := order.NewMemoryStoreWithClock([]order.Order{
				{ID: "ord-1001", CustomerID: "cust-alice", Status: order.StatusPending, UpdatedAt: fixed},
				{ID: "ord-1004", CustomerID: "cust-carol", Status: order.StatusDelivered, UpdatedAt: fixed},
			}, func() time.Time { return fixed })
			handler := api.NewServer(store, newTestLogger()).Handler()

			req := httptest.NewRequest(http.MethodPost, "/orders/"+tc.orderID+"/status", strings.NewReader(tc.body))
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d, body = %s", rec.Code, tc.wantCode, rec.Body.String())
			}
			if tc.notContain != "" && strings.Contains(rec.Body.String(), tc.notContain) {
				t.Fatalf("response leaked sensitive value %q: %s", tc.notContain, rec.Body.String())
			}
		})
	}
}

func TestPostOrderStatus_MeeraRegression(t *testing.T) {
	t.Parallel()

	store := order.NewMemoryStore(order.DefaultSeedOrders())
	handler := api.NewServer(store, newTestLogger()).Handler()

	// Attacker tries to cancel Alice's pending order ord-1001.
	attackBody := bytes.NewBufferString(`{"customer_id":"cust-attacker","status":"cancelled"}`)
	attackReq := httptest.NewRequest(http.MethodPost, "/orders/ord-1001/status", attackBody)
	attackReq.Header.Set("Content-Type", "application/json")
	attackRec := httptest.NewRecorder()
	handler.ServeHTTP(attackRec, attackReq)

	if attackRec.Code != http.StatusForbidden {
		t.Fatalf("attacker status = %d, want 403", attackRec.Code)
	}
	if strings.Contains(attackRec.Body.String(), "cust-alice") || strings.Contains(attackRec.Body.String(), "pending") {
		t.Fatalf("403 response leaked order owner or status: %s", attackRec.Body.String())
	}

	// Verify Alice's order remains pending.
	getReq := httptest.NewRequest(http.MethodGet, "/orders/ord-1001", nil)
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", getRec.Code)
	}
	if !strings.Contains(getRec.Body.String(), `"pending"`) {
		t.Fatalf("expected order to remain pending, got: %s", getRec.Body.String())
	}
}

type failingStore struct{}

func (f failingStore) Get(context.Context, string) (order.Order, error) {
	return order.Order{}, errors.New("secret-db-connection-string://password123")
}

func (f failingStore) UpdateStatus(context.Context, string, string, order.Status) (order.Order, error) {
	return order.Order{}, errors.New("secret-internal-stack-trace")
}

func TestInternalErrorDoesNotLeak(t *testing.T) {
	t.Parallel()

	handler := api.NewServer(failingStore{}, newTestLogger()).Handler()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/orders/ord-1001", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret-db-connection-string") {
		t.Fatalf("internal error leaked in HTTP response: %s", rec.Body.String())
	}
}

func TestHTTP_ConcurrentUpdates(t *testing.T) {
	t.Parallel()

	store := order.NewMemoryStore([]order.Order{
		{ID: "ord-live", CustomerID: "cust-alice", Status: order.StatusPending},
	})
	ts := httptest.NewServer(api.NewServer(store, newTestLogger()).Handler())
	defer ts.Close()

	client := ts.Client()
	const workers = 24
	const perWorker = 15

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				switch id % 3 {
				case 0:
					resp, err := client.Get(ts.URL + "/orders/ord-live")
					if err != nil {
						t.Errorf("GET error: %v", err)
						return
					}
					_ = resp.Body.Close()
					if resp.StatusCode != http.StatusOK {
						t.Errorf("GET status = %d, want 200", resp.StatusCode)
						return
					}
				case 1:
					payload := `{"customer_id":"cust-mallory","status":"cancelled"}`
					resp, err := client.Post(ts.URL+"/orders/ord-live/status", "application/json", strings.NewReader(payload))
					if err != nil {
						t.Errorf("POST attacker error: %v", err)
						return
					}
					_ = resp.Body.Close()
					if resp.StatusCode != http.StatusForbidden {
						t.Errorf("attacker POST status = %d, want 403", resp.StatusCode)
						return
					}
				case 2:
					statuses := []string{"confirmed", "shipped", "delivered"}
					payload := `{"customer_id":"cust-alice","status":"` + statuses[j%len(statuses)] + `"}`
					resp, err := client.Post(ts.URL+"/orders/ord-live/status", "application/json", strings.NewReader(payload))
					if err != nil {
						t.Errorf("POST owner error: %v", err)
						return
					}
					_ = resp.Body.Close()
					if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusConflict {
						t.Errorf("owner POST status = %d, want 200 or 409", resp.StatusCode)
						return
					}
				}
			}
		}(i)
	}
	wg.Wait()

	finalOrder, err := store.Get(context.Background(), "ord-live")
	if err != nil {
		t.Fatalf("final store.Get error: %v", err)
	}
	if finalOrder.Status == order.StatusCancelled {
		t.Fatalf("order was cancelled by unauthorized concurrent request!")
	}
}
