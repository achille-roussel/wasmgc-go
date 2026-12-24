package main

import (
	"io"
	"net/http"
	"os"
	"syscall/js"
	"time"
)

func main() {
	// Sync reentrant path: forEach during js.call forwards element args.
	sum := 0
	fn := js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) > 0 {
			sum += args[0].Int()
		}
		return nil
	})
	arr := js.Global().Get("Array").New()
	arr.Call("push", 3)
	arr.Call("push", 4)
	arr.CallValue("forEach", fn.Value)
	fn.Release()
	println("sum", sum)

	obj := js.Global().Get("Object").New()
	if !obj.InstanceOf(js.Global().Get("Object")) {
		println("instanceof fail")
		os.Exit(1)
	}

	// CopyBytesToJS / CopyBytesToGo against a Uint8Array.
	u8 := js.Global().Get("Uint8Array").New(4)
	if n := js.CopyBytesToJS(u8, []byte{1, 2, 3, 4}); n != 4 {
		println("copy to js fail", n)
		os.Exit(1)
	}
	dst := make([]byte, 4)
	if m := js.CopyBytesToGo(dst, u8); m != 4 || dst[0] != 1 || dst[3] != 4 {
		println("copy to go fail", m, dst[0], dst[3])
		os.Exit(1)
	}
	println("copy ok")

	// ValueOf(Func): Function.Invoke(f) boxes Func through any (GOROOT issue38093).
	invoked := make(chan struct{})
	inv := js.FuncOf(func(this js.Value, args []js.Value) any {
		close(invoked)
		return nil
	})
	ctor := js.Global().Get("Function").New("cb", "cb();")
	ctor.Invoke(inv)
	<-invoked
	inv.Release()
	println("invoke func ok")

	// Promise.then fires the FuncOf callback asynchronously.
	thenDone := make(chan int, 1)
	thenCB := js.FuncOf(func(this js.Value, args []js.Value) any {
		n := 0
		if len(args) > 0 {
			n = args[0].Int()
		}
		thenDone <- n
		return nil
	})
	js.Global().Get("Promise").Call("resolve", 9).CallValue("then", thenCB.Value)
	println("then", <-thenDone)
	thenCB.Release()

	// Async promising path + JSPI park (Sleep) + channel from setTimeout.
	done := make(chan int, 1)
	cb := js.FuncOf(func(this js.Value, args []js.Value) any {
		time.Sleep(5 * time.Millisecond)
		n := 0
		if len(args) > 0 {
			n = args[0].Int()
		}
		done <- n
		return nil
	})
	js.Global().CallValue("setTimeout", cb.Value, js.ValueOf(1), js.ValueOf(42))
	println("async", <-done)
	cb.Release()

	// http.Get from a host callback (JSPI fetch on the promising turn).
	if len(os.Args) > 1 {
		url := os.Args[1]
		httpDone := make(chan string, 1)
		hcb := js.FuncOf(func(this js.Value, args []js.Value) any {
			resp, err := http.Get(url)
			if err != nil {
				httpDone <- "err"
				return nil
			}
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			httpDone <- string(b)
			return nil
		})
		js.Global().CallValue("setTimeout", hcb.Value, js.ValueOf(0))
		println("http", <-httpDone)
		hcb.Release()
	}

	println("ok")
}
