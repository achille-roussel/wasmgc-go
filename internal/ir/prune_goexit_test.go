package ir

import (
	"strings"
	"testing"
)

func TestPruneUnusedGoexit_dropsHandlersWhenCallIsDead(t *testing.T) {
	src := `low
func export "run" main.run() {
  call main.main()
  return
}

func main.main() {
  try {
    return
  } catch $go.goexit (exn exn) {
    call runtime.goexit()
    unreachable
  }
}

func dead.pull() {
  call runtime.Goexit()
  return
}

func runtime.Goexit() {
  return
}

func runtime.goexit() {
  return
}
`
	m, err := Parse("test.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	PruneUnusedGoexit(m)
	text := Format(m)
	if strings.Contains(text, "$go.goexit") {
		t.Fatalf("dead Goexit call kept handler:\n%s", text)
	}
	PruneUnreachable(m)
	if m.LookupFunc("runtime.Goexit") != nil || m.LookupFunc("runtime.goexit") != nil {
		t.Fatal("unreachable Goexit helpers survived DCE")
	}
}

func TestPruneUnusedGoexit_keepsHandlersWhenCalled(t *testing.T) {
	src := `low
func export "run" main.run() {
  call main.main()
  return
}

func main.main() {
  try {
    call runtime.Goexit()
    return
  } catch $go.goexit (exn exn) {
    call runtime.goexit()
    unreachable
  }
}

func runtime.Goexit() {
  return
}

func runtime.goexit() {
  return
}
`
	m, err := Parse("test.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	PruneUnusedGoexit(m)
	text := Format(m)
	if !strings.Contains(text, "$go.goexit") {
		t.Fatalf("live Goexit call lost handler:\n%s", text)
	}
}
