// Node CLI compiled with wasmgc-go build -target=node (default).
//
// Exercises flag/os.Args, filesystem temp files, httptest + net/http client,
// encoding/json, regexp, slices/sort, time, WaitGroup, and context timeouts.
// See README.md for build and run commands.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

type record struct {
	Name  string `json:"name"`
	Score int    `json:"score"`
}

func main() {
	inPath := flag.String("in", "", "input JSON array of {name,score}")
	outPath := flag.String("out", "", "output path for sorted JSON (default: temp file)")
	workers := flag.Int("workers", 3, "concurrent fetch workers")
	flag.Parse()

	if *inPath == "" {
		fmt.Fprintln(os.Stderr, "usage: node-cli -in records.json [-out out.json] [-workers N]")
		os.Exit(2)
	}

	raw, err := os.ReadFile(*inPath)
	if err != nil {
		fail("read input: " + err.Error())
	}
	var recs []record
	if err := json.Unmarshal(raw, &recs); err != nil {
		fail("json: " + err.Error())
	}

	// Filter names with a regexp, then sort by score descending / name ascending.
	re := regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
	filtered := make([]record, 0, len(recs))
	for _, r := range recs {
		if re.MatchString(r.Name) {
			filtered = append(filtered, r)
		}
	}
	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].Score != filtered[j].Score {
			return filtered[i].Score > filtered[j].Score
		}
		return filtered[i].Name < filtered[j].Name
	})
	names := make([]string, len(filtered))
	for i, r := range filtered {
		names[i] = r.Name
	}
	slices.Sort(names) // stable alphabetical list for the summary line

	out := *outPath
	cleanup := ""
	if out == "" {
		dir, err := os.MkdirTemp("", "wasmgc-node-cli-")
		if err != nil {
			fail("mkdirtemp: " + err.Error())
		}
		cleanup = dir
		out = filepath.Join(dir, "sorted.json")
	}
	encoded, err := json.Marshal(filtered)
	if err != nil {
		fail("marshal: " + err.Error())
	}
	if err := os.WriteFile(out, encoded, 0o644); err != nil {
		fail("write: " + err.Error())
	}
	if cleanup != "" {
		defer os.RemoveAll(cleanup)
	}

	// In-process HTTP server via httptest; concurrent clients with timeout.
	// Request.URL is a string in this rewrite (not *url.URL).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL
		if i := strings.LastIndex(name, "/echo/"); i >= 0 {
			name = name[i+len("/echo/"):]
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"echo": name,
			"when": time.Now().UTC().Format(time.RFC3339),
		})
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	type result struct {
		name string
		body string
		err  string
	}
	results := make([]result, len(filtered))
	var wg sync.WaitGroup
	sem := make(chan struct{}, *workers)
	for i, r := range filtered {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/echo/"+name, nil)
			if err != nil {
				results[i] = result{name: name, err: err.Error()}
				return
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				results[i] = result{name: name, err: err.Error()}
				return
			}
			b, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				results[i] = result{name: name, err: err.Error()}
				return
			}
			results[i] = result{name: name, body: strings.TrimSpace(string(b))}
		}(i, r.Name)
	}
	wg.Wait()

	fmt.Printf("records %d filtered %d out %s\n", len(recs), len(filtered), out)
	fmt.Printf("names %s\n", strings.Join(names, ","))
	for _, r := range results {
		if r.err != "" {
			fmt.Printf("fetch %s ERR %s\n", r.name, r.err)
			continue
		}
		fmt.Printf("fetch %s %s\n", r.name, r.body)
	}
	fmt.Println("ok")
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}
