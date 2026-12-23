package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"time"
)

func main() {
	base := os.Args[1]
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	done := make(chan string, 1)
	go func() {
		req, err := http.NewRequestWithContext(ctx, "GET", base+"/stream-slow", nil)
		if err != nil {
			done <- "reqerr"
			return
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			// Context deadline during Do or body is the regression signal.
			done <- "canceled"
			return
		}
		_, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			done <- "canceled"
			return
		}
		done <- "ok"
	}()

	select {
	case s := <-done:
		println(s)
	case <-time.After(3 * time.Second):
		println("timeout")
	}
}
