package pkgp

type MyStruct struct{ N int }

func PanicStruct()  { panic(MyStruct{42}) }
func PanicComplex() { panic(complex(1, 2)) }
func PanicSlice()   { panic([]int{1, 2}) }
func PanicInt()     { panic(42) }
func PanicMap()     { panic(map[string]int{"a": 1}) }
