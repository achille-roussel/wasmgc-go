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

// envSlot is one Setenv/Unsetenv overlay. A slice avoids pulling map
// runtime into programs that only look up TZ / GOROOT.
type envSlot struct {
	key string
	val string
	set bool
}

var (
	envSlots   []envSlot
	envCleared bool
)

func envFind(key string) int {
	for i := 0; i < len(envSlots); i++ {
		if envSlots[i].key == key {
			return i
		}
	}
	return -1
}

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
	i := envFind(key)
	if i >= 0 {
		if !envSlots[i].set {
			return "", false
		}
		return envSlots[i].val, true
	}
	if envCleared {
		return "", false
	}
	return getEnvString(key)
}

func Setenv(key, value string) {
	i := envFind(key)
	if i >= 0 {
		envSlots[i].val = value
		envSlots[i].set = true
		return
	}
	envSlots = append(envSlots, envSlot{key: key, val: value, set: true})
}

// Unsetenv removes key from the overlay and hides any host value.
func Unsetenv(key string) {
	i := envFind(key)
	if i >= 0 {
		envSlots[i].val = ""
		envSlots[i].set = false
		return
	}
	envSlots = append(envSlots, envSlot{key: key, set: false})
}

// Clearenv drops the host environment and every overlay entry.
func Clearenv() {
	envSlots = nil
	envCleared = true
}

// EnvCleared reports whether Clearenv has run.
func EnvCleared() bool { return envCleared }

// EnvOverlayLen returns the number of overlay slots.
func EnvOverlayLen() int { return len(envSlots) }

// EnvOverlay returns overlay slot i.
func EnvOverlay(i int) (key, val string, set bool) {
	s := envSlots[i]
	return s.key, s.val, s.set
}
