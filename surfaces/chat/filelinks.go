package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/server/hostclient"
)

// fileLinks gives each file of a session an address that a person can open.
// A server has one for each file. Otherwise the file is saved in a private
// temporary folder, which the system cleans up later. It isn't deleted at
// exit, since the links stay in the terminal's scrollback.
type fileLinks struct {
	s *hostclient.Session
	// remote is true with --connect. secret is true when that server wants a
	// token. A link never has the token, so a browser can't open the server's
	// address, and /show downloads the file.
	remote, secret bool
}

// errOnShow says that the file is not here yet, and /show gets it.
var errOnShow = errors.New("the server wants a token")

// saveTimeout limits how long one file can hold up the screen.
const saveTimeout = 30 * time.Second

// address returns where p's file is. download is true when the user asked for
// it, and lets it download from a server.
func (f *fileLinks) address(ctx context.Context, p part, download bool) (string, error) {
	if p.hash != "" && f.remote {
		if !f.secret {
			return f.s.BlobURL(p.hash, p.kind), nil
		}
		if !download {
			return "", errOnShow
		}
	}
	ctx, cancel := context.WithTimeout(ctx, saveTimeout)
	defer cancel()
	path, err := f.save(ctx, p)
	if err != nil {
		return "", err
	}
	return (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")}).String(), nil
}

// extensions are the types that keep their own ending. A desktop opens one by
// its ending, and an SVG or a web page can run scripts when it opens from disk.
// So those are saved as text, and a type that isn't here as .bin.
var extensions = map[string]string{
	"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp",
	"audio/mpeg": ".mp3", "audio/wav": ".wav", "audio/ogg": ".ogg", "audio/flac": ".flac",
	"video/mp4": ".mp4", "video/webm": ".webm",
}

func extension(kind string) string {
	switch ext := extensions[kind]; {
	case ext != "":
		return ext
	case strings.HasPrefix(kind, "text/"), strings.HasSuffix(kind, "+xml"), strings.HasSuffix(kind, "json"):
		return ".txt"
	}
	return ".bin"
}

// saveDir is this process's folder for saved files.
var saveDir = sync.OnceValues(func() (string, error) { return os.MkdirTemp("", "agentchat-files-") })

// save writes p's file and returns its path. The name comes from the content's
// hash and never from the tool. A file that is there already is not read again.
func (f *fileLinks) save(ctx context.Context, p part) (string, error) {
	hash := p.hash
	var body io.Reader
	if hash == "" {
		data, err := base64.StdEncoding.DecodeString(p.data)
		if err != nil {
			return "", errors.New("the tool sent it in a broken encoding")
		}
		hash, body = agent.BlobHash(data), strings.NewReader(string(data))
	}
	dir, err := saveDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, strings.TrimPrefix(hash, "sha256:")[:16]+extension(p.kind))
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if body == nil {
		blob, err := f.s.Blob(ctx, hash)
		if err != nil {
			return "", err
		}
		defer blob.Close()
		body = blob
	}
	tmp, err := os.CreateTemp(dir, "part-")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(tmp, body)
	if err = errors.Join(err, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", fmt.Errorf("saving the file: %w", err)
	}
	return path, nil
}

// maxRead limits what read takes into memory.
const maxRead = maxPictureBytes

// read returns p's bytes, which a server or the event itself has.
func (f *fileLinks) read(ctx context.Context, p part) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, saveTimeout)
	defer cancel()
	path, err := f.save(ctx, p)
	if err != nil {
		return nil, err
	}
	in, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	raw, err := io.ReadAll(io.LimitReader(in, maxRead+1))
	if err == nil && len(raw) > maxRead {
		err = errors.New("it is too big")
	}
	return raw, err
}
