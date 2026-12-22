// Copyright 2020 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package tzdata provides an embedded copy of the timezone database.
// If this package is imported anywhere in the program, then if
// the time package cannot find tzdata files on the system,
// it will use this embedded information.
//
// Importing this package will increase the size of a program by about
// 450 KB.
//
// This package should normally be imported by a program's main package,
// not by a library. Libraries normally shouldn't decide whether to
// include the timezone database in a program.
//
// This rewrite registers the zip with time.RegisterEmbeddedTZData.
// The upstream package uses go:linkname, which this compiler does not wire.
package tzdata

import "time"

func init() {
	time.RegisterEmbeddedTZData(zipBytes())
}
