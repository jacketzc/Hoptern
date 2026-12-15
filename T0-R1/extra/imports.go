package main

import (
	"debug/elf"
	"debug/pe"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

func main() {
	for _, p := range os.Args[1:] {
		var libs []string
		if f, e := pe.Open(p); e == nil {
			// Go's debug/pe does not implement ImportedLibraries on all toolchains.
			syms, e := f.ImportedSymbols()
			if e != nil {
				panic(e)
			}
			seen := map[string]bool{}
			for _, s := range syms {
				for i := len(s) - 1; i >= 0; i-- {
					if s[i] == ':' {
						seen[s[i+1:]] = true
						break
					}
				}
			}
			for s := range seen {
				libs = append(libs, s)
			}
			f.Close()
		} else {
			eFile, e := elf.Open(p)
			if e != nil {
				panic(e)
			}
			libs, e = eFile.ImportedLibraries()
			if e != nil {
				panic(e)
			}
			eFile.Close()
		}
		sort.Strings(libs)
		fmt.Println(filepath.Base(p), libs)
	}
}
