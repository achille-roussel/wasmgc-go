package main

import (
	"errors"
	"os"
	"strings"
	"syscall"
)

func fail(msg string) {
	println("FAIL " + msg)
	os.Exit(1)
}

func main() {
	root, err := os.MkdirTemp("", "wasmgc-os-fs-")
	if err != nil {
		fail("MkdirTemp " + err.Error())
	}
	defer os.RemoveAll(root)
	if strings.Contains(root, "XXXXXX") {
		fail("MkdirTemp left XXXXXX in " + root)
	}
	if !strings.Contains(root, "wasmgc-os-fs-") {
		fail("MkdirTemp name " + root)
	}

	if err := os.Chdir(root); err != nil {
		fail("Chdir " + err.Error())
	}
	wd, err := os.Getwd()
	if err != nil || wd == "" {
		fail("Getwd")
	}

	dir := "sub"
	if err := os.MkdirAll(dir+"/nested", 0755); err != nil {
		fail("MkdirAll " + err.Error())
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		fail("Stat dir")
	}

	path := dir + "/file.txt"
	f, err := os.Create(path)
	if err != nil {
		fail("Create " + err.Error())
	}
	n, err := f.Write([]byte("hello-os"))
	if err != nil || n != 8 {
		fail("Write")
	}
	if _, err := f.Seek(0, os.SEEK_SET); err != nil {
		fail("Seek " + err.Error())
	}
	buf := make([]byte, 16)
	n, err = f.Read(buf)
	if err != nil || string(buf[:n]) != "hello-os" {
		fail("Read")
	}
	fst, err := f.Stat()
	if err != nil || fst.Size() != 8 || fst.IsDir() {
		fail("File.Stat")
	}
	if err := f.Close(); err != nil {
		fail("Close")
	}

	got, err := os.ReadFile(path)
	if err != nil || string(got) != "hello-os" {
		fail("ReadFile")
	}

	rf, err := os.Open(path)
	if err != nil {
		fail("Open " + err.Error())
	}
	if _, err := rf.Seek(6, os.SEEK_SET); err != nil {
		fail("Seek Open")
	}
	n, err = rf.Read(buf)
	rf.Close()
	if err != nil || string(buf[:n]) != "os" {
		fail("Read after Seek")
	}

	if err := os.WriteFile(dir+"/other.txt", []byte("xyz"), 0644); err != nil {
		fail("WriteFile " + err.Error())
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		fail("ReadDir " + err.Error())
	}
	if len(ents) != 3 {
		fail("ReadDir count")
	}
	if ents[0].Name() != "file.txt" || ents[1].Name() != "nested" || ents[2].Name() != "other.txt" {
		fail("ReadDir names")
	}
	if !ents[1].IsDir() {
		fail("nested IsDir")
	}

	df, err := os.Open(dir)
	if err != nil {
		fail("Open dir")
	}
	dents, err := df.ReadDir(-1)
	df.Close()
	if err != nil || len(dents) != 3 {
		fail("File.ReadDir")
	}

	renamed := dir + "/renamed.txt"
	if err := os.Rename(path, renamed); err != nil {
		fail("Rename " + err.Error())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		fail("Stat after Rename")
	}
	if _, err := os.Stat(renamed); err != nil {
		fail("Stat renamed")
	}

	tf, err := os.CreateTemp(root, "tmp-*")
	if err != nil {
		fail("CreateTemp " + err.Error())
	}
	tname := tf.Name()
	tf.Write([]byte("t"))
	tf.Close()
	if _, err := os.Stat(tname); err != nil {
		fail("CreateTemp Stat")
	}

	_, err = os.Open(dir + "/missing.txt")
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		fail("ErrNotExist")
	}
	_, err = os.Stat(dir + "/missing.txt")
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		fail("Stat ErrNotExist")
	}

	if err := os.Mkdir(dir, 0755); err == nil || !errors.Is(err, os.ErrExist) {
		fail("Mkdir ErrExist")
	}

	if !errors.Is(syscall.EACCES, os.ErrPermission) || !errors.Is(syscall.EPERM, os.ErrPermission) {
		fail("Errno permission")
	}
	if !errors.Is(syscall.ENOENT, os.ErrNotExist) || !errors.Is(syscall.EEXIST, os.ErrExist) {
		fail("Errno notexist/exist")
	}
	permErr := &os.PathError{Op: "open", Path: "denied", Err: syscall.EACCES}
	if !errors.Is(permErr, os.ErrPermission) || !os.IsPermission(permErr) {
		fail("PathError EACCES")
	}
	if _, err := os.Open("/etc/shadow"); err == nil {
		// Root can open the file; the errno checks above still cover EACCES.
	} else if !errors.Is(err, os.ErrPermission) {
		fail("Open shadow " + err.Error())
	}

	if _, err := os.ReadDir("/proc/self/fd"); err != nil {
		fail("ReadDir proc fd " + err.Error())
	}

	if err := os.RemoveAll(root); err != nil {
		fail("RemoveAll " + err.Error())
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		fail("Stat after RemoveAll")
	}

	println("ok")
}
