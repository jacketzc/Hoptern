package main

import (
	"errors"
	"os"

	"github.com/ebitengine/purego"
)

func privateEditDir(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	f, err := openLocalEntry(dir, true)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Chmod(0700)
}

// Use the desktop's text/plain application explicitly. Opening the URI
// through its inferred type can run a launcher or select a non-editor.
func systemTextEditor(name string) error {
	var defaultApp func(string, int32) uintptr
	var fileForPath func(string) uintptr
	var appendFile func(uintptr, uintptr) uintptr
	var launch func(uintptr, uintptr, uintptr, uintptr) int32
	var unref, freeList func(uintptr)
	for symbol, dst := range map[string]any{
		"g_app_info_get_default_for_type": &defaultApp,
		"g_file_new_for_path":             &fileForPath,
		"g_list_append":                   &appendFile,
		"g_app_info_launch":               &launch,
		"g_object_unref":                  &unref,
		"g_list_free":                     &freeList,
	} {
		addr, err := purego.Dlsym(purego.RTLD_DEFAULT, symbol)
		if err != nil || addr == 0 {
			return os.ErrNotExist
		}
		purego.RegisterFunc(dst, addr)
	}
	app := defaultApp("text/plain", 0)
	if app == 0 {
		return os.ErrNotExist
	}
	defer unref(app)
	file := fileForPath(name)
	if file == 0 {
		return os.ErrInvalid
	}
	defer unref(file)
	files := appendFile(0, file)
	defer freeList(files)
	if launch(app, files, 0, 0) == 0 {
		return os.ErrInvalid
	}
	return nil
}
