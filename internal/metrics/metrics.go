package metrics

import (
	"fmt"
	"net/http"
	"sync/atomic"
)

var durationBucketsSeconds = []float64{0.1, 0.5, 1, 2, 5, 10, 30}

type Registry struct {
	jobsSubmitted int64
	jobsCompleted int64
	jobsFailed    int64
	jobsPoisoned  int64
	queueDepth    int64
	durationSum   int64
	durationCount int64
	bucketCounts  []int64
}

func New() *Registry {
	return &Registry{
		bucketCounts: make([]int64, len(durationBucketsSeconds)),
	}
}

// Counters use atomic ops rather than a mutex: this registry is written from many
// concurrent worker goroutines and read by the /metrics handler on every scrape.
func (r *Registry) IncJobsSubmitted() { atomic.AddInt64(&r.jobsSubmitted, 1) }
func (r *Registry) IncJobsCompleted() { atomic.AddInt64(&r.jobsCompleted, 1) }
func (r *Registry) IncJobsFailed()    { atomic.AddInt64(&r.jobsFailed, 1) }
func (r *Registry) IncJobsPoisoned()  { atomic.AddInt64(&r.jobsPoisoned, 1) }

// SetQueueDepth feeds hermes_queue_depth, the exact signal the Prometheus Adapter
// turns into the HPA's external scaling metric; a stale or wrong value here directly
// mis-scales the worker fleet.
func (r *Registry) SetQueueDepth(n int64) {
	atomic.StoreInt64(&r.queueDepth, n)
}

func (r *Registry) ObserveJobDuration(seconds float64) {
	atomic.AddInt64(&r.durationSum, int64(seconds*1_000_000))
	atomic.AddInt64(&r.durationCount, 1)
	for i, upperBound := range durationBucketsSeconds {
		if seconds <= upperBound {
			atomic.AddInt64(&r.bucketCounts[i], 1)
		}
	}
}

func (r *Registry) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")

		fmt.Fprintln(w, "# HELP hermes_jobs_submitted_total Jobs accepted via POST /jobs.")
		fmt.Fprintln(w, "# TYPE hermes_jobs_submitted_total counter")
		fmt.Fprintf(w, "hermes_jobs_submitted_total %d\n", atomic.LoadInt64(&r.jobsSubmitted))

		fmt.Fprintln(w, "# HELP hermes_jobs_completed_total Jobs processed successfully.")
		fmt.Fprintln(w, "# TYPE hermes_jobs_completed_total counter")
		fmt.Fprintf(w, "hermes_jobs_completed_total %d\n", atomic.LoadInt64(&r.jobsCompleted))

		fmt.Fprintln(w, "# HELP hermes_jobs_failed_total Job attempts that errored (may still retry).")
		fmt.Fprintln(w, "# TYPE hermes_jobs_failed_total counter")
		fmt.Fprintf(w, "hermes_jobs_failed_total %d\n", atomic.LoadInt64(&r.jobsFailed))

		fmt.Fprintln(w, "# HELP hermes_jobs_poisoned_total Jobs that exhausted all retry attempts.")
		fmt.Fprintln(w, "# TYPE hermes_jobs_poisoned_total counter")
		fmt.Fprintf(w, "hermes_jobs_poisoned_total %d\n", atomic.LoadInt64(&r.jobsPoisoned))

		fmt.Fprintln(w, "# HELP hermes_queue_depth Current length of the main Redis job list.")
		fmt.Fprintln(w, "# TYPE hermes_queue_depth gauge")
		fmt.Fprintf(w, "hermes_queue_depth %d\n", atomic.LoadInt64(&r.queueDepth))

		fmt.Fprintln(w, "# HELP hermes_job_duration_seconds End-to-end job processing time.")
		fmt.Fprintln(w, "# TYPE hermes_job_duration_seconds histogram")
		for i, upperBound := range durationBucketsSeconds {
			fmt.Fprintf(w, "hermes_job_duration_seconds_bucket{le=\"%g\"} %d\n", upperBound, atomic.LoadInt64(&r.bucketCounts[i]))
		}
		count := atomic.LoadInt64(&r.durationCount)
		fmt.Fprintf(w, "hermes_job_duration_seconds_bucket{le=\"+Inf\"} %d\n", count)
		fmt.Fprintf(w, "hermes_job_duration_seconds_sum %f\n", float64(atomic.LoadInt64(&r.durationSum))/1_000_000)
		fmt.Fprintf(w, "hermes_job_duration_seconds_count %d\n", count)
	}
}
