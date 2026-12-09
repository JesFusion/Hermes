package handlers

import (
	"encoding/json"
	"net/http"

	"hermes-dispatch/internal/job"
	"hermes-dispatch/internal/metrics"
)

type Pusher interface {
	PushRaw(data []byte) error
}

type submitRequest struct {
	Type           string `json:"type"`
	Payload        string `json:"payload"`
	IdempotencyKey string `json:"idempotency_key"`
}

type submitResponse struct {
	JobID          string `json:"job_id"`
	IdempotencyKey string `json:"idempotency_key"`
}

func NewSubmitJobHandler(q Pusher, reg *metrics.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req submitRequest
		// Decode silently ignores unknown fields; fine for an internal service, but a
		// public API would want DisallowUnknownFields() to catch client typos early.
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json body: "+err.Error(), http.StatusBadRequest)
			return
		}

		if req.Type == "" || req.Payload == "" {
			http.Error(w, "type and payload are required fields", http.StatusBadRequest)
			return
		}

		j, err := job.New(req.Type, req.Payload, req.IdempotencyKey)
		if err != nil {
			http.Error(w, "internal error creating job", http.StatusInternalServerError)
			return
		}

		data, err := j.Encode()
		if err != nil {
			http.Error(w, "internal error encoding job", http.StatusInternalServerError)
			return
		}

		if err := q.PushRaw(data); err != nil {
			http.Error(w, "queue unavailable: "+err.Error(), http.StatusServiceUnavailable)
			return
		}

		reg.IncJobsSubmitted()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(submitResponse{JobID: j.ID, IdempotencyKey: j.IdempotencyKey})
	}
}
