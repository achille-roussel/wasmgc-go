package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
)

func join(ss []string) string {
	out := ""
	for i, s := range ss {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}

func main() {
	h := make(http.Header)
	h.Set("content-type", "text/plain")
	h.Add("X-Test", "a")
	h.Add("x-test", "b")
	println("canon", http.CanonicalHeaderKey("x-foo-bar"))
	println("get", h.Get("Content-Type"), h.Get("CONTENT-TYPE"))
	println("values", join(h.Values("X-Test")))
	cl := h.Clone()
	h.Del("x-test")
	println("del", h.Get("X-Test"), "clone", join(cl.Values("X-Test")))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/hook", strings.NewReader("payload"))
	req.Header.Set("X-Req", "one")
	req.Header.Add("X-Req", "two")
	http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Resp", r.Header.Get("X-Req"))
		w.Header().Add("X-Multi", "m1")
		w.Header().Add("X-Multi", "m2")
		w.WriteHeader(201)
		buf := make([]byte, 16)
		n, _ := r.Body.Read(buf)
		println("handler", r.Method, r.URL, string(buf[:n]), join(r.Header.Values("X-Req")))
		_, _ = w.Write([]byte("created"))
	}).ServeHTTP(rec, req)
	println("rec", rec.Code, rec.Header().Get("X-Resp"), join(rec.Header().Values("X-Multi")), rec.Body.String())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Echo-Method", r.Method)
		w.Header().Set("X-Echo-H", r.Header.Get("Authorization"))
		buf := make([]byte, 32)
		n, _ := r.Body.Read(buf)
		w.WriteHeader(202)
		_, _ = w.Write(buf[:n])
	}))
	defer srv.Close()
	req2, err := http.NewRequest("PUT", srv.URL+"/item", strings.NewReader("put-body"))
	if err != nil {
		println("newreq", err.Error())
		return
	}
	req2.Header.Set("Authorization", "Bearer z")
	resp, err := http.DefaultClient.Do(req2)
	if err != nil {
		println("do", err.Error())
		return
	}
	got := resp.Body.String()
	_ = resp.Body.Close()
	println("srv", resp.Status, resp.StatusCode, resp.Header.Get("X-Echo-Method"), resp.Header.Get("X-Echo-H"), got)

	rec2 := httptest.NewRecorder()
	http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Result", "ok")
		w.WriteHeader(204)
	}).ServeHTTP(rec2, httptest.NewRequest("GET", "/r", nil))
	res := rec2.Result()
	println("result", res.Status, res.StatusCode, res.Header.Get("X-Result"), res.Proto)
	_ = res.Body.Close()
}
