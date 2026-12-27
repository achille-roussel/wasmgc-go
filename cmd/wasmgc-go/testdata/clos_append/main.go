package main

func main() {
	var q []string
	live := map[string]bool{}
	mark := func(name string) {
		if live[name] {
			return
		}
		live[name] = true
		q = append(q, name)
	}
	mark("main.run")
	n := 0
	for len(q) > 0 {
		name := q[0]
		q = q[1:]
		n++
		if name == "main.run" {
			mark("main.main")
		}
	}
	println(n, live["main.main"])
}
