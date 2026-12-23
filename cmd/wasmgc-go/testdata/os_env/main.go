package main

import (
	"os"
	"syscall"
)

func fail(msg string) {
	println("FAIL " + msg)
	os.Exit(1)
}

func envHas(env []string, want string) bool {
	for i := 0; i < len(env); i++ {
		if env[i] == want {
			return true
		}
	}
	return false
}

func envKeyPresent(env []string, key string) bool {
	prefix := key + "="
	for i := 0; i < len(env); i++ {
		e := env[i]
		if len(e) >= len(prefix) && e[:len(prefix)] == prefix {
			return true
		}
	}
	return false
}

func main() {
	if os.Getenv("WASMGC_OS_ENV") != "from-host" {
		fail("initial Getenv")
	}
	v, ok := os.LookupEnv("WASMGC_OS_ENV")
	if !ok || v != "from-host" {
		fail("initial LookupEnv")
	}
	sv, sok := syscall.Getenv("WASMGC_OS_ENV")
	if !sok || sv != "from-host" {
		fail("syscall.Getenv")
	}
	if !envHas(os.Environ(), "WASMGC_OS_ENV=from-host") {
		fail("Environ missing host key")
	}

	if err := os.Setenv("WASMGC_A", "1"); err != nil {
		fail("Setenv A")
	}
	if err := os.Setenv("WASMGC_B", "2"); err != nil {
		fail("Setenv B")
	}
	if os.Getenv("WASMGC_A") != "1" || os.Getenv("WASMGC_B") != "2" {
		fail("two Setenv keys")
	}
	if os.Getenv("WASMGC_OS_ENV") != "from-host" {
		fail("host key after Setenv")
	}

	if err := os.Setenv("WASMGC_OS_ENV", "mutated"); err != nil {
		fail("Setenv mutate")
	}
	if os.Getenv("WASMGC_OS_ENV") != "mutated" {
		fail("Getenv mutated")
	}
	if !envHas(os.Environ(), "WASMGC_OS_ENV=mutated") {
		fail("Environ mutated")
	}

	if err := os.Unsetenv("WASMGC_OS_ENV"); err != nil {
		fail("Unsetenv")
	}
	if _, ok := os.LookupEnv("WASMGC_OS_ENV"); ok {
		fail("LookupEnv after Unsetenv")
	}
	if os.Getenv("WASMGC_OS_ENV") != "" {
		fail("Getenv after Unsetenv")
	}
	if envKeyPresent(os.Environ(), "WASMGC_OS_ENV") {
		fail("Environ still has unset key")
	}
	if _, ok := syscall.Getenv("WASMGC_OS_ENV"); ok {
		fail("syscall.Getenv after Unsetenv")
	}

	os.Clearenv()
	if os.Getenv("WASMGC_A") != "" || os.Getenv("WASMGC_B") != "" {
		fail("Clearenv left keys")
	}
	if len(os.Environ()) != 0 {
		fail("Environ after Clearenv")
	}
	if len(syscall.Environ()) != 0 {
		fail("syscall.Environ after Clearenv")
	}

	if err := os.Setenv("WASMGC_AFTER", "ok"); err != nil {
		fail("Setenv after Clearenv")
	}
	if os.Getenv("WASMGC_AFTER") != "ok" {
		fail("Getenv after Clearenv Setenv")
	}
	if !envHas(os.Environ(), "WASMGC_AFTER=ok") {
		fail("Environ after Clearenv Setenv")
	}
	if os.Getenv("WASMGC_OS_ENV") != "" {
		fail("host key after Clearenv")
	}

	println("ok")
}
