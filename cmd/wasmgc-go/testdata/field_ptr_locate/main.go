package main

// Locate-style pointer-to-struct-field (**node) in a loop — the pattern
// that previously leaked temps across IR regions in go/token.(*tree).locate.

type node struct {
	key         int
	left, right *node
}

type tree struct {
	root *node
}

func (t *tree) locate(k int) (pos **node, parent *node) {
	pos, x := &t.root, t.root
	for x != nil {
		if k < x.key {
			pos, x, parent = &x.left, x.left, x
		} else if k > x.key {
			pos, x, parent = &x.right, x.right, x
		} else {
			break
		}
	}
	return pos, parent
}

func (t *tree) insert(k int) {
	pos, _ := t.locate(k)
	if *pos == nil {
		*pos = &node{key: k}
	}
}

func main() {
	var t tree
	t.insert(2)
	t.insert(1)
	t.insert(3)
	if t.root == nil || t.root.key != 2 {
		panic("root")
	}
	if t.root.left == nil || t.root.left.key != 1 {
		panic("left")
	}
	if t.root.right == nil || t.root.right.key != 3 {
		panic("right")
	}
	pos, parent := t.locate(1)
	if parent == nil || parent.key != 2 || *pos == nil || (*pos).key != 1 {
		panic("locate")
	}
	println("ok")
}
