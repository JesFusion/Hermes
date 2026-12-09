package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"hermes-dispatch/internal/handlers"
	"hermes-dispatch/internal/health"
	"hermes-dispatch/internal/metrics"
	"hermes-dispatch/internal/queue"
)

func main() {
	port := getenv("PORT", "8080")
	redisAddr := getenv("REDIS_ADDR", "localhost:6379")
	mainKey := getenv("QUEUE_MAIN_KEY", "hermes:jobs")
	processingKey := getenv("QUEUE_PROCESSING_KEY", "hermes:processing:api")
	poisonKey := getenv("QUEUE_POISON_KEY", "hermes:poison")

	// API only ever pushes; ProcessingKey/PoisonKey are unused here but required by Config for symmetry with the worker.
	q, err := queue.Dial(queue.Config{
		Addr:          redisAddr,
		MainKey:       mainKey,
		ProcessingKey: processingKey,
		PoisonKey:     poisonKey,
	})
	if err != nil {
		log.Fatalf("fatal: connecting to redis at %s: %v", redisAddr, err)
	}
	defer q.Close()

	reg := metrics.New()

	mux := http.NewServeMux()
	mux.HandleFunc("/jobs", handlers.NewSubmitJobHandler(q, reg))
	mux.HandleFunc("/healthz", health.Liveness())
	mux.HandleFunc("/readyz", health.Readiness(q))
	mux.HandleFunc("/metrics", reg.Handler())

	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      mux,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("hermes-api listening on :%s (redis=%s)", port, redisAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("fatal: http server: %v", err)
		}
	}()

	// Catch SIGTERM so k8s pod termination drains in-flight requests instead of severing them mid-response.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	<-sigCh

	log.Println("shutdown signal received, draining in-flight requests...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("warning: graceful shutdown did not finish cleanly: %v", err)
	}
	log.Println("hermes-api shut down cleanly")
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
