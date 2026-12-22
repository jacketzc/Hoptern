package main

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func startupError(err error) { fmt.Fprintln(os.Stderr, "Hoptern:", err) }

const (
	nativeLibrary = "libghostty-vt.so"
	nativeDigest  = "9dcd8af0de67778a561f436cb673a9fb1738be8fa00849dad49606baed1e57d7"
	addressInUse  = unix.EADDRINUSE
)
