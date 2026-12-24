package runtime

// Live js.FuncOf callbacks. Deadlock detection exempts parks only while at
// least one callback is registered (FuncOf without Release). Reachability of
// FuncOf alone is not enough: after every Release, a park with no timer is a
// real deadlock.

var jsLiveCallbacks int32

// JSCallbackAdd records a newly registered host callback.
func JSCallbackAdd() {
	jsLiveCallbacks++
}

// JSCallbackDrop records Func.Release of a still-live callback.
func JSCallbackDrop() {
	if jsLiveCallbacks > 0 {
		jsLiveCallbacks--
	}
}

// jsCallbacksLive reports 1 while any js.Func callback is still registered.
func jsCallbacksLive() int32 {
	if jsLiveCallbacks > 0 {
		return 1
	}
	return 0
}
