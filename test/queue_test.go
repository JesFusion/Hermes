package test

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hermes-dispatch/internal/queue"
)

// fakeRedis implements just enough RESP to exercise redis_queue.go's wire encoding and
// decoding against a real TCP socket, without requiring an actual Redis instance in CI.
type fakeRedis struct {
	mu       sync.Mutex
	lists    map[string][]string
	listener net.Listener
}

func startFakeRedis(t *testing.T) (addr string, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("fake redis listen: %v", err)
	}
	fr := &fakeRedis{lists: make(map[string][]string), listener: ln}
	go fr.acceptLoop()
	return ln.Addr().String(), func() { ln.Close() }
}

func (fr *fakeRedis) acceptLoop() {
	for {
		conn, err := fr.listener.Accept()
		if err != nil {
			return
		}
		go fr.handleConn(conn)
	}
}

func (fr *fakeRedis) handleConn(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		args, err := readCommand(r)
		if err != nil {
			return
		}
		reply := fr.dispatch(args)
		conn.Write([]byte(reply))
	}
}

func readCommand(r *bufio.Reader) ([]string, error) {
	header, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	header = strings.TrimRight(header, "\r\n")
	if len(header) == 0 || header[0] != '*' {
		return nil, fmt.Errorf("fake redis: expected array header, got %q", header)
	}
	n, err := strconv.Atoi(header[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, n)
	for i := 0; i < n; i++ {
		lenLine, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		lenLine = strings.TrimRight(lenLine, "\r\n")
		length, err := strconv.Atoi(lenLine[1:])
		if err != nil {
			return nil, err
		}
		buf := make([]byte, length+2)
		if _, err := readFullTest(r, buf); err != nil {
			return nil, err
		}
		args[i] = string(buf[:length])
	}
	return args, nil
}

func readFullTest(r *bufio.Reader, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (fr *fakeRedis) dispatch(args []string) string {
	if len(args) == 0 {
		return "-ERR empty command\r\n"
	}
	fr.mu.Lock()
	defer fr.mu.Unlock()

	switch strings.ToUpper(args[0]) {
	case "PING":
		return "+PONG\r\n"
	case "LPUSH":
		key, val := args[1], args[2]
		fr.lists[key] = append([]string{val}, fr.lists[key]...)
		return fmt.Sprintf(":%d\r\n", len(fr.lists[key]))
	case "LLEN":
		return fmt.Sprintf(":%d\r\n", len(fr.lists[args[1]]))
	case "LREM":
		key, val := args[1], args[3]
		list := fr.lists[key]
		for i, item := range list {
			if item == val {
				fr.lists[key] = append(list[:i], list[i+1:]...)
				return ":1\r\n"
			}
		}
		return ":0\r\n"
	case "BRPOPLPUSH":
		src, dst := args[1], args[2]
		list := fr.lists[src]
		if len(list) == 0 {
			return "$-1\r\n"
		}
		val := list[len(list)-1]
		fr.lists[src] = list[:len(list)-1]
		fr.lists[dst] = append([]string{val}, fr.lists[dst]...)
		return fmt.Sprintf("$%d\r\n%s\r\n", len(val), val)
	default:
		return "-ERR unknown command\r\n"
	}
}

func TestPushAndLen(t *testing.T) {
	addr, stop := startFakeRedis(t)
	defer stop()

	q, err := queue.Dial(queue.Config{Addr: addr, MainKey: "jobs", ProcessingKey: "processing", PoisonKey: "poison"})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer q.Close()

	if err := q.PushRaw([]byte(`{"id":"1"}`)); err != nil {
		t.Fatalf("push: %v", err)
	}
	n, err := q.Len()
	if err != nil {
		t.Fatalf("len: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected queue depth 1, got %d", n)
	}
}

func TestPopAckRoundTrip(t *testing.T) {
	addr, stop := startFakeRedis(t)
	defer stop()

	q, err := queue.Dial(queue.Config{Addr: addr, MainKey: "jobs", ProcessingKey: "processing", PoisonKey: "poison"})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer q.Close()

	payload := []byte(`{"id":"abc"}`)
	if err := q.PushRaw(payload); err != nil {
		t.Fatalf("push: %v", err)
	}

	got, err := q.PopRaw(time.Second)
	if err != nil {
		t.Fatalf("pop: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("expected %s, got %s", payload, got)
	}

	if err := q.AckRaw(got); err != nil {
		t.Fatalf("ack: %v", err)
	}
}

func TestPopNoJobReturnsErrNoJob(t *testing.T) {
	addr, stop := startFakeRedis(t)
	defer stop()

	q, err := queue.Dial(queue.Config{Addr: addr, MainKey: "empty-queue", ProcessingKey: "processing", PoisonKey: "poison"})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer q.Close()

	_, err = q.PopRaw(time.Second)
	if err != queue.ErrNoJob {
		t.Fatalf("expected ErrNoJob, got %v", err)
	}
}
