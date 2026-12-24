package main

import "fmt"

func main() {
	defer func() { fmt.Println("recovered:", recover()) }()
	var p *int
	_ = *p
}
