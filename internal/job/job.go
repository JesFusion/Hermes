package job

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"time"
)

type Job struct {
	ID             string    `json:"id"`
	Type           string    `json:"type"`
	Payload        string    `json:"payload"`
	IdempotencyKey string    `json:"idempotency_key"`
	Attempts       int       `json:"attempts"`
	MaxAttempts    int       `json:"max_attempts"`
	CreatedAt      time.Time `json:"created_at"`
}

const defaultMaxAttempts = 5

func New(jobType string, payload string, idempotencyKey string) (*Job, error) {
	id, err := randomHex(16)
	if err != nil {
		return nil, fmt.Errorf("job: generating id: %w", err)
	}

	// Caller-less idempotency key is derived from type+payload, not the job ID, so two
	// identical submissions hash to the same key even though each gets a fresh random ID.
	if idempotencyKey == "" {
		sum := sha256.Sum256([]byte(jobType + "|" + payload))
		idempotencyKey = hex.EncodeToString(sum[:])
	}

	return &Job{
		ID:             id,
		Type:           jobType,
		Payload:        payload,
		IdempotencyKey: idempotencyKey,
		Attempts:       0,
		MaxAttempts:    defaultMaxAttempts,
		CreatedAt:      time.Now().UTC(),
	}, nil
}

func (j *Job) Encode() ([]byte, error) {
	return json.Marshal(j)
}

func Decode(data []byte) (*Job, error) {
	var j Job
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, fmt.Errorf("job: decoding: %w", err)
	}
	return &j, nil
}

func (j *Job) Exhausted() bool {
	return j.Attempts >= j.MaxAttempts
}

// NextBackoff is exponential, capped at 60s so a permanently-broken job still gets
// retried at a steady interval instead of backing off indefinitely toward MaxAttempts.
func (j *Job) NextBackoff() time.Duration {
	seconds := math.Pow(2, float64(j.Attempts))
	if seconds > 60 {
		seconds = 60
	}
	return time.Duration(seconds) * time.Second
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
