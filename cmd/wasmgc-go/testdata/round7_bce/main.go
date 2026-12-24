// run

package main

func rangeOK() {
	s := []int{1, 2, 3}
	sum := 0
	for i := range s {
		sum += s[i]
	}
	println(sum)
}

// Shrinking s inside the loop must still bounds-check s[i].
func rangeShrinkPanics() {
	defer func() {
		if recover() == nil {
			panic("want bounds panic")
		}
		println("caught-shrink")
	}()
	s := []int{1, 2, 3}
	for i := range s {
		s = s[:0]
		_ = s[i]
	}
}

// Mutating the range index must still bounds-check.
func rangeMutIndexPanics() {
	defer func() {
		if recover() == nil {
			panic("want bounds panic")
		}
		println("caught-idx")
	}()
	s := []int{1, 2}
	for i := range s {
		i = 99
		_ = s[i]
	}
}

// C-style for with reassigned slice must still check.
func cstyleReassignPanics() {
	defer func() {
		if recover() == nil {
			panic("want bounds panic")
		}
		println("caught-cstyle")
	}()
	s := []int{1, 2, 3}
	for i := 0; i < len(s); i++ {
		s = nil
		_ = s[i]
	}
}

// Outlined checks must remain recover()-catchable.
func outlinedRecover() {
	defer func() {
		if recover() == nil {
			panic("want bounds panic")
		}
		println("caught-outlined")
	}()
	s := []int{1}
	_ = s[5]
}

func main() {
	rangeOK()
	rangeShrinkPanics()
	rangeMutIndexPanics()
	cstyleReassignPanics()
	outlinedRecover()
}
