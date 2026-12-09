package queue

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ErrNoJob = errors.New("queue: no job available")

// mu serializes access to the single connection; this is deliberately not a connection
// pool, so a blocking BRPOPLPUSH on one Queue stalls every other call through it.
// Each worker goroutine dials its own Queue to avoid head-of-line blocking.
type Queue struct {
	conn          net.Conn
	reader        *bufio.Reader
	mu            sync.Mutex
	mainKey       string
	processingKey string
	poisonKey     string
}

type Config struct {
	Addr          string
	MainKey       string
	ProcessingKey string
	PoisonKey     string
	DialTimeout   time.Duration
}

func Dial(cfg Config) (*Queue, error) {
	if cfg.DialTimeout == 0 {
		cfg.DialTimeout = 5 * time.Second
	}
	conn, err := net.DialTimeout("tcp", cfg.Addr, cfg.DialTimeout)
	if err != nil {
		return nil, fmt.Errorf("queue: dial %s: %w", cfg.Addr, err)
	}
	q := &Queue{
		conn:          conn,
		reader:        bufio.NewReader(conn),
		mainKey:       cfg.MainKey,
		processingKey: cfg.ProcessingKey,
		poisonKey:     cfg.PoisonKey,
	}
	if err := q.Ping(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("queue: ping after dial: %w", err)
	}
	return q, nil
}

func (q *Queue) Close() error {
	return q.conn.Close()
}

func (q *Queue) PushRaw(data []byte) error {
	_, err := q.do("LPUSH", q.mainKey, string(data))
	return err
}

// PopRaw uses BRPOPLPUSH so a job that's popped but never acked (worker crash) stays
// visible in processingKey instead of vanishing; this is the reliable-queue pattern.
func (q *Queue) PopRaw(timeout time.Duration) ([]byte, error) {
	seconds := int(timeout.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	q.conn.SetReadDeadline(time.Now().Add(timeout + 5*time.Second))
	reply, err := q.do("BRPOPLPUSH", q.mainKey, q.processingKey, strconv.Itoa(seconds))
	q.conn.SetReadDeadline(time.Time{})
	if err != nil {
		return nil, err
	}
	if reply == nil {
		return nil, ErrNoJob
	}
	str, ok := reply.(string)
	if !ok {
		return nil, fmt.Errorf("queue: unexpected BRPOPLPUSH reply type %T", reply)
	}
	return []byte(str), nil
}

func (q *Queue) AckRaw(data []byte) error {
	_, err := q.do("LREM", q.processingKey, "1", string(data))
	return err
}

func (q *Queue) RequeueRaw(data []byte) error {
	if _, err := q.do("LREM", q.processingKey, "1", string(data)); err != nil {
		return fmt.Errorf("queue: requeue lrem: %w", err)
	}
	if _, err := q.do("LPUSH", q.mainKey, string(data)); err != nil {
		return fmt.Errorf("queue: requeue lpush: %w", err)
	}
	return nil
}

func (q *Queue) PoisonRaw(data []byte) error {
	if _, err := q.do("LREM", q.processingKey, "1", string(data)); err != nil {
		return fmt.Errorf("queue: poison lrem: %w", err)
	}
	if _, err := q.do("LPUSH", q.poisonKey, string(data)); err != nil {
		return fmt.Errorf("queue: poison lpush: %w", err)
	}
	return nil
}

func (q *Queue) Len() (int64, error) {
	reply, err := q.do("LLEN", q.mainKey)
	if err != nil {
		return 0, err
	}
	n, ok := reply.(int64)
	if !ok {
		return 0, fmt.Errorf("queue: unexpected LLEN reply type %T", reply)
	}
	return n, nil
}

func (q *Queue) Ping() error {
	_, err := q.do("PING")
	return err
}

func (q *Queue) do(args ...string) (interface{}, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, arg := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(arg), arg)
	}
	if _, err := q.conn.Write([]byte(b.String())); err != nil {
		return nil, fmt.Errorf("queue: write: %w", err)
	}
	return readReply(q.reader)
}

func readReply(r *bufio.Reader) (interface{}, error) {
	line, err := readLine(r)
	if err != nil {
		return nil, fmt.Errorf("queue: read reply header: %w", err)
	}
	if len(line) == 0 {
		return nil, fmt.Errorf("queue: empty reply line")
	}

	switch line[0] {
	case '+':
		return line[1:], nil
	case '-':
		return nil, fmt.Errorf("queue: redis error: %s", line[1:])
	case ':':
		n, err := strconv.ParseInt(line[1:], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("queue: parsing integer reply: %w", err)
		}
		return n, nil
	case '$':
		n, err := strconv.Atoi(line[1:])
		if err != nil {
			return nil, fmt.Errorf("queue: parsing bulk length: %w", err)
		}
		if n == -1 {
			return nil, nil
		}
		buf := make([]byte, n+2) // +2 for the trailing \r\n RESP always appends after a bulk string's payload
		if _, err := readFull(r, buf); err != nil {
			return nil, fmt.Errorf("queue: read bulk body: %w", err)
		}
		return string(buf[:n]), nil
	case '*':
		n, err := strconv.Atoi(line[1:])
		if err != nil {
			return nil, fmt.Errorf("queue: parsing array length: %w", err)
		}
		if n == -1 {
			return nil, nil
		}
		items := make([]interface{}, n)
		for i := 0; i < n; i++ {
			item, err := readReply(r)
			if err != nil {
				return nil, err
			}
			items[i] = item
		}
		return items, nil
	default:
		return nil, fmt.Errorf("queue: unknown reply type byte %q", line[0])
	}
}

func readLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func readFull(r *bufio.Reader, buf []byte) (int, error) {
	return io.ReadFull(r, buf)
}
