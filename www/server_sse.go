package www

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

type SseClient struct {
	ch         chan *SseMessage
	remoteAddr string
	id         uint64

	mu              sync.Mutex
	lastMessageId   uint64
	lastMessageSent time.Time
	overflow        bool
}

func (c *SseClient) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return fmt.Sprintf("id=%d, ip=%s, lastMessageId=%d, lastMessageSent=%s, chan=%d, overflow=%v",
		c.id, c.remoteAddr, c.lastMessageId, c.lastMessageSent.Format(time.RFC3339), len(c.ch), c.overflow)
}

type SseMessage struct {
	id    uint64
	data  string
	event string
	retry int
}

func (m *SseMessage) String() string {
	var buffer bytes.Buffer

	if m.retry > 0 {
		fmt.Fprintf(&buffer, "retry: %d\n", m.retry)
	}
	if len(m.event) > 0 {
		fmt.Fprintf(&buffer, "event: %s\n", m.event)
	}
	data := strings.ReplaceAll(m.data, "\r\n", "\n")
	data = strings.ReplaceAll(data, "\r", "\n")
	fmt.Fprintf(&buffer, "data: %s\n", strings.ReplaceAll(data, "\n", "\ndata: "))
	if m.id > 0 {
		fmt.Fprintf(&buffer, "id: %d\n", m.id)
	}
	buffer.WriteString("\n")

	return buffer.String()
}

type SseBroker struct {
	messages   chan string
	done       chan struct{}
	threadDone chan struct{}
	threadOnce sync.Once
	stopped    bool

	mu            sync.Mutex
	clients       map[uint64]*SseClient
	nextClientId  uint64
	nextMessageId uint64

	debugLog bool
}

func (b *SseBroker) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	sb := strings.Builder{}
	fmt.Fprintf(&sb, "SSE: clients=%d, nextId=%d\n", len(b.clients), b.nextMessageId)
	for _, cli := range b.clients {
		fmt.Fprintf(&sb, "  %s\n", cli.String())
	}
	return sb.String()
}

func (b *SseBroker) makeMessage(str string) *SseMessage {
	b.nextMessageId++
	msg := &SseMessage{id: b.nextMessageId, data: str, event: "", retry: 1000}
	if b.debugLog {
		log.Print("SSE: " + msg.String())
	}
	return msg
}

func (b *SseBroker) SseThread() {
	if b.done == nil {
		return
	}
	b.threadOnce.Do(func() {
		defer close(b.threadDone)
		for {
			select {
			case <-b.done:
				return
			case str := <-b.messages:
				b.mu.Lock()
				if b.stopped {
					b.mu.Unlock()
					return
				}
				if b.debugLog {
					log.Println("SSE: new broadcast message")
				}
				msg := b.makeMessage(str)
				for _, cli := range b.clients {
					select {
					case cli.ch <- msg:
					default:
						cli.mu.Lock()
						cli.overflow = true
						cli.mu.Unlock()
						log.Println("SSE: channel overflow", cli.String())
					}
				}
				b.mu.Unlock()
			}
		}
	})
}

func StartSseBroker(debugLog bool) *SseBroker {
	b := &SseBroker{
		clients:    make(map[uint64]*SseClient),
		messages:   make(chan string),
		done:       make(chan struct{}),
		threadDone: make(chan struct{}),
		debugLog:   debugLog,
	}
	go b.SseThread()
	return b
}

func (b *SseBroker) Stop() {
	b.mu.Lock()
	if !b.stopped {
		b.stopped = true
		if b.done != nil {
			close(b.done)
		}
		for id, cli := range b.clients {
			delete(b.clients, id)
			close(cli.ch)
		}
	}
	b.mu.Unlock()

	if b.threadDone != nil {
		<-b.threadDone
	}
}

func (b *SseBroker) MakeMessage(str string) *SseMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.makeMessage(str)
}

// SendMessage broadcast simple string
func (b *SseBroker) SendMessage(msg string) {
	if b.done == nil {
		return
	}
	select {
	case <-b.done:
	case b.messages <- msg:
	}
}

func (b *SseBroker) SendMap(msg map[string]interface{}) error {
	buffer, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	b.SendMessage(string(buffer))
	return nil
}

func (b *SseBroker) ClientCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.clients)
}

func (b *SseBroker) addClient(cli *SseClient) bool {
	if b.stopped || b.done == nil || cli == nil || cli.ch == nil {
		return false
	}

	cli.mu.Lock()
	if cli.id != 0 {
		cli.mu.Unlock()
		return false
	}
	b.nextClientId++
	cli.id = b.nextClientId
	b.clients[cli.id] = cli
	cli.mu.Unlock()

	if b.debugLog {
		log.Println("SSE: connect", cli.String())
	}
	return true
}

func (b *SseBroker) AddClient(cli *SseClient) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.addClient(cli)
}

func (b *SseBroker) DelClient(cli *SseClient) {
	if cli == nil {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	cli.mu.Lock()
	id := cli.id
	cli.mu.Unlock()

	if b.clients[id] != cli {
		return
	}
	if b.debugLog {
		log.Println("SSE: disconnect", cli.String())
	}
	delete(b.clients, id)
	close(cli.ch)
}

func ReadUserIP(r *http.Request) string {
	ip := r.Header.Get("X-Real-Ip")
	if ip == "" {
		ip = r.Header.Get("X-Forwarded-For")
	}
	if ip == "" {
		ip = r.RemoteAddr
	}
	return ip
}

// ServeHTTP handles and HTTP request at the "/events/" URL
func (b *SseBroker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if b.debugLog {
		log.Print("SSE: SseBroker.ServeHTTP started")
	}

	defer func() {
		if b.debugLog {
			log.Print("SSE: SseBroker.ServeHTTP exited")
		}
	}()

	_, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "SSE: Streaming unsupported!", http.StatusInternalServerError)
		return
	}

	if r.Method != "GET" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	cli := &SseClient{
		ch:         make(chan *SseMessage, 10),
		remoteAddr: ReadUserIP(r),
	}
	b.mu.Lock()
	if !b.addClient(cli) {
		b.mu.Unlock()
		http.Error(w, "SSE broker stopped", http.StatusServiceUnavailable)
		return
	}
	greeting := b.makeMessage("{}")
	b.mu.Unlock()

	defer b.DelClient(cli)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Transfer-Encoding", "chunked")

	controller := http.NewResponseController(w)
	write := func(data string) bool {
		select {
		case <-b.done:
			return false
		case <-r.Context().Done():
			return false
		default:
		}
		if err := controller.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		if _, err := fmt.Fprint(w, data); err != nil {
			return false
		}
		if err := controller.Flush(); err != nil {
			return false
		}
		if err := controller.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		return true
	}
	send := func(msg *SseMessage) bool {
		if !write(msg.String()) {
			return false
		}
		cli.mu.Lock()
		cli.lastMessageId = msg.id
		cli.lastMessageSent = time.Now()
		cli.mu.Unlock()
		return true
	}
	if !send(greeting) {
		return
	}

	keepalive := time.NewTicker(30 * time.Second)
	defer keepalive.Stop()

	ctx := r.Context()
	for {
		select {
		case <-b.done:
			return
		case <-ctx.Done():
			return
		case msg, open := <-cli.ch:
			if !open || !send(msg) {
				return
			}
		case <-keepalive.C:
			if !write(":\n\n") {
				return
			}
			cli.mu.Lock()
			cli.lastMessageSent = time.Now()
			cli.mu.Unlock()
		}
	}
}
