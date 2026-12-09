package main

import (
	"context"
	"log"
	"math/rand"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"hermes-dispatch/internal/health"
	"hermes-dispatch/internal/job"
	"hermes-dispatch/internal/metrics"
	"hermes-dispatch/internal/queue"
)

func main() {
	port := getenv("PORT", "9090")
	redisAddr := getenv("REDIS_ADDR", "localhost:6379")
	mainKey := getenv("QUEUE_MAIN_KEY", "hermes:jobs")
	processingKey := getenv("QUEUE_PROCESSING_KEY", "hermes:processing:worker")
	poisonKey := getenv("QUEUE_POISON_KEY", "hermes:poison")
	concurrency := getenvInt("WORKER_CONCURRENCY", 4)
	failureRate := getenvFloat("SIMULATED_FAILURE_RATE", 0.1)

	reg := metrics.New()

	ctrlConn, err := queue.Dial(queue.Config{Addr: redisAddr, MainKey: mainKey, ProcessingKey: processingKey, PoisonKey: poisonKey})
	if err != nil {
		log.Fatalf("fatal: control connection to redis at %s: %v", redisAddr, err)
	}
	defer ctrlConn.Close()

	ctx, cancel := context.WithCancel(context.Background())

	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wc, err := queue.Dial(queue.Config{Addr: redisAddr, MainKey: mainKey, ProcessingKey: processingKey, PoisonKey: poisonKey})
		if err != nil {
			log.Fatalf("fatal: worker %d connection to redis: %v", i, err)
		}
		wg.Add(1)
		go runWorker(ctx, &wg, i, wc, reg, failureRate)
	}

	wg.Add(1)
	go pollQueueDepth(ctx, &wg, ctrlConn, reg)

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", health.Liveness())
	mux.HandleFunc("/readyz", health.Readiness(ctrlConn))
	mux.HandleFunc("/metrics", reg.Handler())
	srv := &http.Server{Addr: ":" + port, Handler: mux, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second}
	go func() {
		log.Printf("hermes-worker health/metrics listening on :%s (concurrency=%d)", port, concurrency)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("fatal: http server: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	<-sigCh

	log.Println("shutdown signal received, letting in-flight jobs finish...")
	cancel()
	wg.Wait() // blocks until every runWorker goroutine exits its loop; don't shut down the HTTP server before this returns
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	srv.Shutdown(shutdownCtx)
	log.Println("hermes-worker shut down cleanly")
}

func runWorker(ctx context.Context, wg *sync.WaitGroup, id int, q *queue.Queue, reg *metrics.Registry, failureRate float64) {
	defer wg.Done()
	defer q.Close()

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		raw, err := q.PopRaw(5 * time.Second)
		if err == queue.ErrNoJob {
			continue
		}
		if err != nil {
			log.Printf("worker %d: pop error: %v", id, err)
			time.Sleep(time.Second)
			continue
		}

		j, err := job.Decode(raw)
		if err != nil {
			log.Printf("worker %d: poisoning undecodable job: %v", id, err)
			q.PoisonRaw(raw)
			reg.IncJobsPoisoned()
			continue
		}

		start := time.Now()
		procErr := processJob(j, failureRate)
		reg.ObserveJobDuration(time.Since(start).Seconds())

		if procErr == nil {
			if err := q.AckRaw(raw); err != nil {
				log.Printf("worker %d: ack error for job %s: %v", id, j.ID, err)
			}
			reg.IncJobsCompleted()
			continue
		}

		reg.IncJobsFailed()
		j.Attempts++
		if j.Exhausted() {
			log.Printf("worker %d: job %s exhausted retries, poisoning: %v", id, j.ID, procErr)
			q.PoisonRaw(raw)
			reg.IncJobsPoisoned()
			continue
		}

		backoff := j.NextBackoff()
		log.Printf("worker %d: job %s failed (attempt %d), retrying in %s: %v", id, j.ID, j.Attempts, backoff, procErr)
		time.Sleep(backoff)
		newRaw, encErr := j.Encode()
		if encErr != nil {
			log.Printf("worker %d: re-encode error, poisoning job %s: %v", id, j.ID, encErr)
			q.PoisonRaw(raw)
			reg.IncJobsPoisoned()
			continue
		}
		// Ack then push is not atomic: a crash between these two calls drops the retry on the floor.
		// Acceptable here since lost retries just reduce reliability rather than corrupt state, but worth knowing.
		q.AckRaw(raw)
		if err := q.PushRaw(newRaw); err != nil {
			log.Printf("worker %d: requeue push error for job %s: %v", id, j.ID, err)
		}
	}
}

func processJob(j *job.Job, failureRate float64) error {
	switch j.Type {
	case "webhook":
		time.Sleep(200 * time.Millisecond)
	case "resize":
		time.Sleep(1500 * time.Millisecond)
	case "transcode":
		time.Sleep(4 * time.Second)
	default:
		time.Sleep(50 * time.Millisecond)
	}

	if rand.Float64() < failureRate {
		return errSimulatedFailure
	}
	return nil
}

var errSimulatedFailure = &simulatedError{}

type simulatedError struct{}

func (e *simulatedError) Error() string {
	return "simulated downstream failure"
}

func pollQueueDepth(ctx context.Context, wg *sync.WaitGroup, q *queue.Queue, reg *metrics.Registry) {
	defer wg.Done()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if n, err := q.Len(); err == nil {
				reg.SetQueueDepth(n)
			}
		}
	}
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getenvInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func getenvFloat(key string, fallback float64) float64 {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fallback
	}
	return f
}
