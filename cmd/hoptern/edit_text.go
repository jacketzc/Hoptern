package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

var errNotText = errors.New("not an editable text file")

func textCandidate(name string, mode os.FileMode) bool {
	return mode.IsRegular() && mode.Perm()&0111 == 0 && textExtension(name)
}

func textExtension(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".txt", ".md", ".log", ".json", ".yaml", ".yml", ".ini", ".conf", ".csv", ".toml":
		return true
	}
	return false
}

// Scan the whole opened file and check for launcher headers after leading whitespace.
// Bound reads to its original size and reject changes before handing it off.
func checkTextContent(ctx context.Context, f *os.File) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0111 != 0 || st.Size() < 0 {
		return errNotText
	}
	r := bufio.NewReader(fileCopyReader{ctx, io.LimitReader(f, st.Size())})
	const shortcut = "[internetshortcut]"
	// Keep only enough bytes to recognize the longest header, with room for
	// the final UTF-8 rune. Leading whitespace never occupies this buffer.
	var prefix [len(shortcut) + utf8.UTFMax - 1]byte
	header := prefix[:0]
	var n int64
	for n < st.Size() {
		ch, size, err := r.ReadRune()
		if err != nil {
			return err
		}
		if ch == utf8.RuneError && size == 1 || unicode.IsControl(ch) && ch != '\n' && ch != '\r' && ch != '\t' {
			return errNotText
		}
		if len(header) < len(shortcut) && !(len(header) == 0 && (unicode.IsSpace(ch) || n == 0 && ch == '\ufeff')) {
			header = utf8.AppendRune(header, unicode.ToLower(ch))
		}
		n += int64(size)
	}
	if h := string(header); strings.HasPrefix(h, "#!") || strings.HasPrefix(h, "[desktop entry]") || strings.HasPrefix(h, shortcut) {
		return errNotText
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return checkFileEntry(nil, fileEntry{st, f.Name()})
}

func checkTextFile(ctx context.Context, name string) error {
	if !textExtension(name) {
		return errNotText
	}
	f, err := openLocalEntry(name, false)
	if err != nil {
		return err
	}
	defer f.Close()
	return checkTextContent(ctx, f)
}

func launchText(ctx context.Context, exe, name string) error {
	if err := checkTextFile(ctx, name); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if exe == "" {
		return systemTextEditor(name)
	}
	return runTextEditor(exe, name)
}

func runTextEditor(exe, name string) error {
	if !validEditor(exe) {
		return os.ErrInvalid
	}
	cmd := exec.Command(exe, name)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func (a *app) textError(remote bool) {
	if remote {
		a.notice.Set(failure(a.tr("只能编辑普通文本文件。请使用“下载”。", "Only plain text files can be edited. Use Download.")))
	} else {
		a.notice.Set(failure(a.tr("只能打开普通文本文件。请使用“上传”。", "Only plain text files can be opened. Use Upload.")))
	}
}

func (a *app) openLocalText(t *tab, e fileEntry) {
	if !textCandidate(e.Name(), e.Mode()) {
		a.textError(false)
		return
	}
	ctx := t.files.ctx
	a.jobs.Go(func() {
		err := checkFileEntry(nil, e)
		if err == nil {
			err = launchText(ctx, "", e.path)
		}
		if err != nil {
			a.post(func() {
				if ctx.Err() != nil || a.current.Peek() != t {
					return
				}
				if errors.Is(err, errNotText) {
					a.textError(false)
					return
				}
				a.notice.Set(failure(a.tr("无法打开文件，请检查文件和系统默认文本编辑器。", "Cannot open file. Check the file and the system default text editor.")))
			})
		}
	})
}
