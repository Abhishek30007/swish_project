package api

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/Abhishek30007/swish_project/internal/order"
	"golang.org/x/text/language"
)

type orderResponse struct {
	OrderID   string       `json:"order_id"`
	Status    order.Status `json:"status"`
	UpdatedAt time.Time    `json:"updated_at"`
}

type updateStatusRequest struct {
	CustomerID string       `json:"customer_id"`
	Status     order.Status `json:"status"`
}

type errorResponse struct {
	Error string `json:"error"`
}

type healthResponse struct {
	Status string `json:"status"`
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	_, _, _ = language.ParseAcceptLanguage(r.Header.Get("Accept-Language"))
	if !s.ready.Load() {
		s.writeJSON(w, http.StatusServiceUnavailable, healthResponse{Status: "shutting_down"})
		return
	}
	s.writeJSON(w, http.StatusOK, healthResponse{Status: "ok"})
}

func (s *Server) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	orderID := strings.TrimSpace(r.PathValue("id"))
	if orderID == "" {
		s.writeError(w, http.StatusBadRequest, "order_id is required")
		return
	}

	o, err := s.store.Get(r.Context(), orderID)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}

	// Intentionally omit customer_id so public GET responses do not expose order owners.
	s.writeJSON(w, http.StatusOK, orderResponse{
		OrderID:   o.ID,
		Status:    o.Status,
		UpdatedAt: o.UpdatedAt,
	})
}

func (s *Server) handleUpdateOrderStatus(w http.ResponseWriter, r *http.Request) {
	orderID := strings.TrimSpace(r.PathValue("id"))
	if orderID == "" {
		s.writeError(w, http.StatusBadRequest, "order_id is required")
		return
	}

	if !isJSONContentType(r.Header.Get("Content-Type")) {
		s.writeError(w, http.StatusUnsupportedMediaType, "content-type must be application/json")
		return
	}

	req, err := decodeUpdateStatusRequest(w, r)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			s.writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	o, err := s.store.UpdateStatus(r.Context(), orderID, req.CustomerID, req.Status)
	if err != nil {
		s.writeDomainError(w, r, err)
		return
	}

	s.writeJSON(w, http.StatusOK, orderResponse{
		OrderID:   o.ID,
		Status:    o.Status,
		UpdatedAt: o.UpdatedAt,
	})
}

func decodeUpdateStatusRequest(w http.ResponseWriter, r *http.Request) (updateStatusRequest, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	defer func() {
		_ = r.Body.Close()
	}()

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	var req updateStatusRequest
	if err := dec.Decode(&req); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return updateStatusRequest{}, err
		}
		return updateStatusRequest{}, errors.New("invalid JSON payload")
	}

	// Reject trailing tokens after the first JSON object.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return updateStatusRequest{}, errors.New("request body must contain a single JSON object")
	}

	req.CustomerID = strings.TrimSpace(req.CustomerID)
	if req.CustomerID == "" {
		return updateStatusRequest{}, errors.New("customer_id is required")
	}

	req.Status = order.Status(strings.TrimSpace(string(req.Status)))
	if req.Status == "" {
		return updateStatusRequest{}, errors.New("status is required")
	}
	if !req.Status.IsValid() {
		return updateStatusRequest{}, errors.New("invalid order status")
	}

	return req, nil
}

func isJSONContentType(ct string) bool {
	if strings.TrimSpace(ct) == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	return mediaType == "application/json"
}

func (s *Server) writeDomainError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, order.ErrInvalidInput):
		s.writeError(w, http.StatusBadRequest, "invalid order request")
	case errors.Is(err, order.ErrInvalidStatus):
		s.writeError(w, http.StatusBadRequest, "invalid order status")
	case errors.Is(err, order.ErrUnauthorized):
		// Zero-leakage 403: never return actual owner, current status, or timestamps.
		s.writeError(w, http.StatusForbidden, "forbidden: customer does not own this order")
	case errors.Is(err, order.ErrOrderNotFound):
		s.writeError(w, http.StatusNotFound, "order not found")
	case errors.Is(err, order.ErrInvalidTransition):
		s.writeError(w, http.StatusConflict, "invalid order status transition")
	default:
		s.logger.Error("unexpected store error",
			"request_id", requestIDFromContext(r.Context()),
			"method", r.Method,
			"path", r.URL.Path,
			"error", err,
		)
		s.writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

func (s *Server) writeError(w http.ResponseWriter, status int, msg string) {
	s.writeJSON(w, status, errorResponse{Error: msg})
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		s.logger.Error("failed to encode JSON response", "error", err)
	}
}
