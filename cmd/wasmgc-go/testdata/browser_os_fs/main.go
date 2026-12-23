package main

import (
	"errors"
	"os"
	"syscall"
)

func fail(msg string) {
	println("FAIL " + msg)
	os.Exit(1)
}

func isENOSYS(err error) bool {
	return err != nil && errors.Is(err, syscall.ENOSYS)
}

func main() {
	if _, err := os.Open("/tmp/wasmgc-missing"); !isENOSYS(err) {
		fail("Open")
	}
	if _, err := os.Stat("/tmp/wasmgc-missing"); !isENOSYS(err) {
		fail("Stat")
	}
	if _, err := os.ReadDir("/tmp"); !isENOSYS(err) {
		fail("ReadDir")
	}
	if err := os.WriteFile("/tmp/wasmgc-x", []byte("x"), 0644); !isENOSYS(err) {
		fail("WriteFile")
	}
	if err := os.Mkdir("/tmp/wasmgc-dir", 0755); !isENOSYS(err) {
		fail("Mkdir")
	}
	if _, err := os.Getwd(); !isENOSYS(err) {
		fail("Getwd")
	}
	buf := make([]byte, 4)
	if _, err := os.Stdin.Read(buf); !isENOSYS(err) {
		fail("Stdin")
	}
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		fail("DevNull " + err.Error())
	}
	if _, err := f.Write([]byte("discard")); err != nil {
		fail("DevNull Write")
	}
	f.Close()
	println("ok")
}
