package health

import (
	"net/http"
)

type Pinger interface {
	Ping() error
}

// Liveness deliberately never checks Redis: a Redis outage should not get this pod killed and restarted.
func Liveness() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	}
}

// Readiness pulls the pod from Service endpoints on failure but leaves it running, so it
// rejoins automatically once Redis recovers instead of needing a restart.
func Readiness(q Pinger) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if err := q.Ping(); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte("not ready: " + err.Error()))
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ready"))
	}
}
