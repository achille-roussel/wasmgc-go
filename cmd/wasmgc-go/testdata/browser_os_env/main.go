package main

import "os"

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

func main() {
	if os.Getenv("WASMGC_BROWSER_ENV") != "" {
		fail("browser env should start empty")
	}
	if _, ok := os.LookupEnv("WASMGC_BROWSER_ENV"); ok {
		fail("LookupEnv initial")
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
	if !envHas(os.Environ(), "WASMGC_A=1") || !envHas(os.Environ(), "WASMGC_B=2") {
		fail("Environ after Setenv")
	}

	if err := os.Unsetenv("WASMGC_A"); err != nil {
		fail("Unsetenv")
	}
	if _, ok := os.LookupEnv("WASMGC_A"); ok {
		fail("LookupEnv after Unsetenv")
	}
	if os.Getenv("WASMGC_B") != "2" {
		fail("B after Unsetenv A")
	}

	os.Clearenv()
	if len(os.Environ()) != 0 {
		fail("Environ after Clearenv")
	}
	if err := os.Setenv("WASMGC_BROWSER_ENV", "ok"); err != nil {
		fail("Setenv after Clearenv")
	}
	if os.Getenv("WASMGC_BROWSER_ENV") != "ok" {
		fail("Getenv")
	}
	if !envHas(os.Environ(), "WASMGC_BROWSER_ENV=ok") {
		fail("Environ")
	}
	println("ok")
}
