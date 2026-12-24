// Browser app compiled with wasmgc-go build -target=browser.
//
// Exercises syscall/js DOM wiring, js.FuncOf event listeners (with this/args),
// JSPI suspension from a DOM click (http.Get, time.Sleep, channels), and a
// clean keep-alive until the user quits. See README.md for build and serve.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"syscall/js"
	"time"
)

type quote struct {
	ID     int    `json:"id"`
	Author string `json:"author"`
	Text   string `json:"text"`
}

func main() {
	doc := js.Global().Get("document")
	if doc.IsUndefined() {
		println("no document (not a browser)")
		os.Exit(1)
	}

	apiURL := ""
	if len(os.Args) > 1 {
		apiURL = os.Args[1]
	}

	root := doc.Call("getElementById", "app")
	if root.IsUndefined() || root.IsNull() {
		root = doc.Get("body")
	}

	title := el(doc, "h1", "wasmgc-go browser app")
	status := el(doc, "p", "ready")
	status.Set("id", "status")
	out := el(doc, "pre", "")
	out.Set("id", "out")

	btnFetch := el(doc, "button", "Fetch quote")
	btnFetch.Set("id", "btn-fetch")
	btnTick := el(doc, "button", "Tick (sleep)")
	btnTick.Set("id", "btn-tick")
	btnQuit := el(doc, "button", "Quit")
	btnQuit.Set("id", "btn-quit")

	root.Set("textContent", "")
	for _, n := range []js.Value{title, status, btnFetch, btnTick, btnQuit, out} {
		root.CallValue("appendChild", n)
	}

	quit := make(chan struct{})
	var quitOnce sync.Once
	ticks := make(chan string, 4)

	// DOM click handler suspends via JSPI: http.Get (fetch) on this promising turn.
	onFetch := js.FuncOf(func(this js.Value, args []js.Value) any {
		status.Set("textContent", "fetching…")
		text := doFetch(apiURL)
		out.Set("textContent", text)
		status.Set("textContent", "fetched")
		return nil
	})
	btnFetch.CallValue("addEventListener", js.ValueOf("click"), onFetch.Value)

	// Click handler parks with time.Sleep (JSPI) and sends on a channel.
	onTick := js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) > 0 {
			ev := args[0]
			if ev.InstanceOf(js.Global().Get("Event")) {
				ev.Call("preventDefault")
			}
		}
		status.Set("textContent", "ticking…")
		time.Sleep(15 * time.Millisecond)
		msg := fmt.Sprintf("tick at %s", time.Now().UTC().Format(time.RFC3339Nano))
		select {
		case ticks <- msg:
		default:
		}
		out.Set("textContent", msg)
		status.Set("textContent", "ticked")
		return nil
	})
	btnTick.CallValue("addEventListener", js.ValueOf("click"), onTick.Value)

	onQuit := js.FuncOf(func(this js.Value, args []js.Value) any {
		status.Set("textContent", "bye")
		quitOnce.Do(func() { close(quit) })
		return nil
	})
	btnQuit.CallValue("addEventListener", js.ValueOf("click"), onQuit.Value)

	// Background drain so channel send/recv from the tick callback is live.
	go func() {
		for {
			select {
			case <-quit:
				return
			case <-ticks:
			}
		}
	}()

	status.Set("textContent", "ready")
	<-quit

	onFetch.Release()
	onTick.Release()
	onQuit.Release()
	os.Exit(0)
}

func el(doc js.Value, tag, text string) js.Value {
	n := doc.Call("createElement", tag)
	n.Set("textContent", text)
	return n
}

func doFetch(apiURL string) string {
	if apiURL == "" {
		apiURL = "/api/quote"
	}
	resp, err := http.Get(apiURL)
	if err != nil {
		return "error: " + err.Error()
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "error: " + err.Error()
	}
	var q quote
	if err := json.Unmarshal(body, &q); err != nil {
		return "error: " + err.Error() + " body=" + string(body)
	}
	return fmt.Sprintf("%d. %s — %s", q.ID, q.Text, q.Author)
}
