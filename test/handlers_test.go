package test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"hermes-dispatch/internal/handlers"
	"hermes-dispatch/internal/metrics"
)

type fakePusher struct {
	pushed [][]byte
	failOn bool
}

func (f *fakePusher) PushRaw(data []byte) error {
	if f.failOn {
		return errFakePushFailure
	}
	f.pushed = append(f.pushed, data)
	return nil
}

var errFakePushFailure = &pushError{}

type pushError struct{}

func (e *pushError) Error() string { return "fake push failure" }

func TestSubmitJobSuccess(t *testing.T) {
	fp := &fakePusher{}
	reg := metrics.New()
	handler := handlers.NewSubmitJobHandler(fp, reg)

	body := []byte(`{"type":"webhook","payload":"https://example.com/hook"}`)
	req := httptest.NewRequest(http.MethodPost, "/jobs", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	handler(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(fp.pushed) != 1 {
		t.Fatalf("expected exactly one job pushed, got %d", len(fp.pushed))
	}

	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp["job_id"] == "" {
		t.Fatalf("expected a non-empty job_id in response")
	}
}

func TestSubmitJobRejectsMissingFields(t *testing.T) {
	fp := &fakePusher{}
	reg := metrics.New()
	handler := handlers.NewSubmitJobHandler(fp, reg)

	body := []byte(`{"type":""}`)
	req := httptest.NewRequest(http.MethodPost, "/jobs", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	handler(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing payload, got %d", rec.Code)
	}
	if len(fp.pushed) != 0 {
		t.Fatalf("expected no job pushed on validation failure")
	}
}

func TestSubmitJobRejectsWrongMethod(t *testing.T) {
	fp := &fakePusher{}
	reg := metrics.New()
	handler := handlers.NewSubmitJobHandler(fp, reg)

	req := httptest.NewRequest(http.MethodGet, "/jobs", nil)
	rec := httptest.NewRecorder()

	handler(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET, got %d", rec.Code)
	}
}

func TestSubmitJobQueueUnavailable(t *testing.T) {
	fp := &fakePusher{failOn: true}
	reg := metrics.New()
	handler := handlers.NewSubmitJobHandler(fp, reg)

	body := []byte(`{"type":"echo","payload":"hi"}`)
	req := httptest.NewRequest(http.MethodPost, "/jobs", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	handler(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when queue push fails, got %d", rec.Code)
	}
}
