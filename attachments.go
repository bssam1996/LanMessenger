package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

func validDownloadFolder(name string) bool {
	return len(name) > 0 && len(name) <= 80 && safeFilename(name) == name &&
		!strings.ContainsAny(name, "/\\")
}

func safeFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune("<>:\"/\\|?*", r) {
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(name, ". ")
	// Leave room for the unique prefix and Windows path components.
	for len(name) > 180 {
		runes := []rune(name)
		name = string(runes[:len(runes)-1])
	}
	if name == "" || name == "." {
		return "attachment"
	}
	return name
}

func saveAttachment(dir, name string, size int64, body io.Reader) (storedMessage, error) {
	if err := validateMediaDir(dir); err != nil {
		return storedMessage{}, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return storedMessage{}, err
	}
	name = safeFilename(name)
	path := filepath.Join(dir, randomID()+"_"+name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return storedMessage{}, err
	}
	complete := false
	defer func() {
		f.Close()
		if !complete {
			os.Remove(path)
		}
	}()
	var head [512]byte
	n, err := io.ReadFull(body, head[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return storedMessage{}, err
	}
	if _, err = f.Write(head[:n]); err != nil {
		return storedMessage{}, err
	}
	remaining, err := io.Copy(f, io.LimitReader(body, size+1-int64(n)))
	if err != nil {
		return storedMessage{}, err
	}
	if int64(n)+remaining != size {
		return storedMessage{}, errors.New("attachment size did not match the declared size")
	}
	if err = f.Sync(); err != nil {
		return storedMessage{}, err
	}
	if err = f.Close(); err != nil {
		return storedMessage{}, err
	}
	complete = true
	mime := http.DetectContentType(head[:n])
	return storedMessage{Message: Message{Filename: name, Size: size, MIME: mime}, FilePath: path}, nil
}

func previewAllowed(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp",
		"audio/mpeg", "audio/wave", "audio/wav", "audio/ogg", "application/ogg",
		"video/mp4", "video/webm":
		return true
	}
	return false
}
