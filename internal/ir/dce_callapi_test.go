package ir

import "testing"

func TestIsReflectCallAPI(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"reflect.Value.Call", true},
		{"reflect.Value.CallSlice", true},
		// Shared itab wraps (no iface key): must skip DCE of Call via RefFunc.
		{"$go.wrap.reflect_Value.reflect_Value_Call", true},
		{"$go.wrap.reflect_Value.reflect_Value_CallSlice", true},
		// Legacy iface-keyed wrap form.
		{"$go.wrap.fmt_Stringer.reflect_Value.Call", true},
		// Method-expression wrappers must NOT match — ReflectMethodFunc holds
		// ref.func to them (GOROOT/test reflectmethod7).
		{"$go.reflect.mexpr.ptr_reflect_Value.reflect_Value_Call", false},
		{"$go.reflect.mexpr.reflect_Value.reflect_Value_Call", false},
		{"main.T.Call", false},
		{"$go.wrap.main_T.main_T_M", false},
	}
	for _, c := range cases {
		if got := IsReflectCallAPI(c.name); got != c.want {
			t.Errorf("IsReflectCallAPI(%q)=%v want %v", c.name, got, c.want)
		}
	}
}
