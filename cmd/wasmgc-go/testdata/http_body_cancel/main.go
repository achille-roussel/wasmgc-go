package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"time"
)

func main() {
	base := os.Args[1]
	if !checkCancel(base) {
		return
	}
	if !checkDeadline(base) {
		return
	}
	println("canceled")
}

func checkCancel(base string) bool {
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/stream-slow", nil)
	if err != nil {
		println("req", err.Error())
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		println("do", err.Error())
		return false
	}
	buf := make([]byte, 4)
	n, err := resp.Body.Read(buf)
	if err != nil || n != 4 {
		println("chunk", n, err != nil)
		_ = resp.Body.Close()
		return false
	}
	cancel()
	time.Sleep(20 * time.Millisecond)
	_, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !errors.Is(err, context.Canceled) {
		if err != nil {
			println("cancel-other", err.Error())
		} else {
			println("cancel-no-err")
		}
		return false
	}
	return true
}

func checkDeadline(base string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/stream-slow", nil)
	if err != nil {
		println("dreq", err.Error())
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// Deadline during headers/Do is also acceptable if remapped.
		if errors.Is(err, context.DeadlineExceeded) {
			return true
		}
		println("ddo", err.Error())
		return false
	}
	_, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !errors.Is(err, context.DeadlineExceeded) {
		if err != nil {
			println("deadline-other", err.Error())
		} else {
			println("deadline-no-err")
		}
		return false
	}
	return true
}
