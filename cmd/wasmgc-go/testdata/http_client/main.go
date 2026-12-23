package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		println("missing base")
		return
	}
	base := strings.TrimRight(os.Args[1], "/")

	resp, err := http.Post(base+"/echo", "text/plain", strings.NewReader("hello-post"))
	if err != nil {
		println("post", err.Error())
		return
	}
	body := resp.Body.String()
	_ = resp.Body.Close()
	println("post", resp.Status, resp.StatusCode, resp.Proto, resp.Header.Get("X-Echo"), body)

	req, err := http.NewRequest("PUT", base+"/echo", strings.NewReader("hello-put"))
	if err != nil {
		println("new", err.Error())
		return
	}
	req.Header.Set("X-Token", "abc")
	req.Header.Add("X-Multi", "one")
	req.Header.Add("X-Multi", "two")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		println("put", err.Error())
		return
	}
	body = resp.Body.String()
	_ = resp.Body.Close()
	println("put", resp.StatusCode, resp.Header.Get("X-Method"), resp.Header.Get("X-Token"), resp.Header.Get("X-Multi"), body)

	form := make(http.Header)
	form.Set("a", "1")
	form.Add("b", "two")
	resp, err = http.PostForm(base+"/echo", form)
	if err != nil {
		println("form", err.Error())
		return
	}
	body = resp.Body.String()
	_ = resp.Body.Close()
	println("form", resp.StatusCode, body)

	resp, err = http.Get(base + "/stream")
	if err != nil {
		println("stream", err.Error())
		return
	}
	buf := make([]byte, 4)
	n, err := resp.Body.Read(buf)
	println("chunk", n, string(buf[:n]), err == nil)
	rest, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	println("stream", string(rest), resp.ContentLength)

	resp, err = http.Get(base + "/stream")
	if err != nil {
		println("early", err.Error())
		return
	}
	n, _ = resp.Body.Read(buf)
	_ = resp.Body.Close()
	_, err = resp.Body.Read(buf)
	println("early", n, err != nil)

	ctx, cancel := context.WithCancel(context.Background())
	req, _ = http.NewRequestWithContext(ctx, "GET", base+"/hang", nil)
	done := make(chan string, 1)
	go func() {
		_, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- "canceled"
			return
		}
		done <- "ok"
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case s := <-done:
		println("ctx", s)
	case <-time.After(3 * time.Second):
		println("ctx timeout")
	}

	cli := &http.Client{Timeout: 150 * time.Millisecond}
	_, err = cli.Get(base + "/hang")
	println("timeout", err != nil)
}
