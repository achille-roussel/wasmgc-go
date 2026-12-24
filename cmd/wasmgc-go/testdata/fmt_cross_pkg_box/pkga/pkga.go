package pkga

type MyStruct struct{ N int }

func GetStruct() any  { return MyStruct{1} }
func GetFloat() any   { return 3.14 }
func GetComplex() any { return complex(1, 2) }
func GetSlice() any   { return []int{1, 2} }
func GetMap() any     { return map[string]int{"a": 1} }
