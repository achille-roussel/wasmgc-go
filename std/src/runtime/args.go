package runtime

// Process arguments via host imports (docs/design/07).
//
// getArgc / getArg are body-less go.runtime.* imports. getArg copies argv[i]
// into linear memory at ptr (up to max bytes) and returns the full byte
// length (so max=0 queries length). getArgString is filled by codegen: it
// calls getArg and copies host bytes into a Go string (reverse of printstring).
//
// getEnv(keyPtr, keyLen, outPtr, max) copies process.env[key] the same way
// and returns -1 when the key is absent. getEnvString is filled by codegen.

func getArgc() int32
func getArg(i, ptr, max int32) int32
func getArgString(i int32) string
func getEnv(keyPtr, keyLen, outPtr, max int32) int32
func getEnvString(key string) (string, bool)

// readFile copies a host file into linear memory. max=0 queries length;
// returns -1 when the path is missing or unreadable. HostReadFile is filled
// by codegen and is only linked when time zone loading needs it.
func readFile(pathPtr, pathLen, outPtr, max int32) int32
func HostReadFile(path string) ([]byte, bool)

// zoneDump copies one UTC year's Intl transitions into linear memory.
// year is the UTC year to probe. max=0 queries length; returns -1 when the
// host cannot resolve the zone. Empty name means the local zone.
// HostZoneYear is filled by codegen and linked only when time zone loading
// needs a host with no zone files.
func zoneDump(namePtr, nameLen, year, outPtr, max int32) int32
func HostZoneYear(name string, year int32) (string, bool)

// GetArgc returns the number of process arguments from the host.
func GetArgc() int { return int(getArgc()) }

// GetArg returns process argument i as a Go string.
func GetArg(i int) string { return getArgString(int32(i)) }

// Getenv looks up key in the host environment (process.env on Node).
// A single-slot Setenv override (no map) lets testing.T.Setenv work
// without leaking hmap into fmt hello.
var setenvKey, setenvVal string

// GOROOT returns the GOROOT environment variable, or "" if it is unset.
// The wasmgc binary does not bake in a toolchain root.
func GOROOT() string {
	v, ok := Getenv("GOROOT")
	if !ok {
		return ""
	}
	return v
}

func Getenv(key string) (string, bool) {
	if setenvKey != "" && key == setenvKey {
		return setenvVal, true
	}
	return getEnvString(key)
}

func Setenv(key, value string) {
	setenvKey, setenvVal = key, value
}
