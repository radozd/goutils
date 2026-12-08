package www

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/radozd/goutils/logger"
)

// LocalServer - Serve будет запускать локальный браузер и закрываться, когда браузер закроется
var LocalServer bool = false

// DefaultBrowser если пусто, запускается браузер по умолчанию
var DefaultBrowser string

func PanicHandler(w http.ResponseWriter) {
	if r := recover(); r != nil {
		var err error
		switch x := r.(type) {
		case string:
			err = errors.New(x)
		case error:
			err = x
		default:
			err = errors.New("unknown panic")
		}
		log.Print(err)
		log.Print(string(debug.Stack()[:]))
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func ReadInputJSON(w http.ResponseWriter, r *http.Request) map[string]interface{} {
	var data map[string]interface{}
	dec := json.NewDecoder(r.Body)
	err := dec.Decode(&data)
	if err == nil && data == nil {
		err = errors.New("expected JSON object")
	}
	if err == nil {
		var extra any
		err = dec.Decode(&extra)
		if err == io.EOF {
			return data
		}
		if err == nil {
			err = errors.New("unexpected data after JSON object")
		}
	}
	http.Error(w, err.Error(), http.StatusBadRequest)
	return nil
}

// SendJSONBuffer сжимает, проставляет заголовки и отправляет json
func SendJSONBuffer(w http.ResponseWriter, buffer []byte) error {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	writer, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return err
	}
	_, err = writer.Write(buffer)
	return errors.Join(err, writer.Close())
}

func runUntilSomeoneIsConnected(ctx context.Context, serverSSE *SseBroker, programInterrupt chan os.Signal) {
	counter := 0
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for counter < 6 {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if serverSSE.ClientCount() == 0 {
				counter++
			} else {
				counter = 0
			}
		}
	}
	log.Println("SSE: no active clients. Exiting.")
	select {
	case programInterrupt <- os.Interrupt:
	case <-ctx.Done():
	}
}

// Serve запускает преднастроенный сервер и ждет завершения
func Serve(ctx context.Context, port int, page string, serverSSE *SseBroker, programInterrupt chan os.Signal) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sport := ":" + strconv.Itoa(port)
	log.Println("WWW: running at " + sport)

	listener, err := net.Listen("tcp", sport)
	if err != nil {
		log.Fatalf("WWW: listen:%+s\n", err)
	}
	defer listener.Close()

	server := &http.Server{Addr: sport, Handler: nil, ReadTimeout: 5 * time.Minute, WriteTimeout: 5 * time.Minute}
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Fatalf("WWW: listen:%+s\n", err)
		}
	}()

	if LocalServer {
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
			if err := Browse("http://localhost"+sport+page, DefaultBrowser); err != nil {
				log.Println("WWW:", err)
			}

			if serverSSE != nil {
				runUntilSomeoneIsConnected(ctx, serverSSE, programInterrupt)
			}
		}()
	}

	log.Printf("WWW: server started")
	<-ctx.Done()
	cancel()
	log.Printf("WWW: server stopped")

	if serverSSE != nil {
		serverSSE.Stop()
	}

	ctx_shutdown, shutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdown()

	if err = server.Shutdown(ctx_shutdown); err != nil {
		log.Fatalf("WWW: shutdown failed:%+s", err)
	}

	log.Printf("WWW: exited properly")

	if err == http.ErrServerClosed {
		err = nil
	}
	return err
}

func Run(serve func(context.Context, chan os.Signal) error) {
	logger := logger.NewLogger()
	defer logger.Close()
	log.Println("--------------------------------------")

	program_interrupt := make(chan os.Signal, 1)
	signal.Notify(program_interrupt, os.Interrupt)
	defer signal.Stop(program_interrupt)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		select {
		case oscall := <-program_interrupt:
			log.Printf("WWW: system call:%+v", oscall)
			cancel()
		case <-ctx.Done():
		}
	}()

	if err := serve(ctx, program_interrupt); err != nil {
		log.Fatalf("WWW: failed to serve: %+v\n", err)
	}
}
