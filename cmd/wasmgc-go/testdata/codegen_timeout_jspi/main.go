package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"time"
)

// Regression: goroutine blocked on a streaming/HTTP body read combined with
// context.WithTimeout used to emit invalid Wasm (uninitialized non-defaultable
// local) when defer cell hoist ran before string zero-init.
func main() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("abcdefghij"))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
	done := make(chan string, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- "err:" + err.Error()
			return
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			done <- "read:" + err.Error()
			return
		}
		done <- string(b)
	}()
	select {
	case s := <-done:
		fmt.Println(s)
	case <-time.After(3 * time.Second):
		fmt.Println("timeout")
	}
}
