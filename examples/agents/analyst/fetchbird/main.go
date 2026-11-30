// fetchbird downloads the slice of BIRD mini-dev that analyst's bird ladder
// reads (#425): the questions, from Hugging Face at a pinned revision, and
// the SQLite databases those questions use, from BIRD's minidev.zip. The
// zip is about 800 MB, so fetchbird reads its directory and the entries it
// needs with HTTP range requests, a few MB in all. Each file is checked
// against a pinned SHA-256, so a changed upstream file fails loudly instead
// of changing the answers.
//
//	go run ./analyst/fetchbird [-dir <cache>]
//
// The files go to analyst.BirdDir(), unless -dir names another place. A
// file already there with the right hash is left alone.
package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/panyam/chakra/examples/agents/analyst"
)

// questionsURL is mini-dev's SQLite questions at a pinned revision.
const questionsURL = "https://huggingface.co/datasets/birdsql/bird_mini_dev/resolve/5b256b5a9c17478f06ed6912612e9a14d17065c8/data/mini_dev_sqlite.jsonl"

// zipURL is BIRD's mini-dev package, and zipSize its length, which
// zip.NewReader needs up front.
const (
	zipURL  = "https://bird-bench.oss-cn-beijing.aliyuncs.com/minidev.zip"
	zipSize = 800943648
)

func main() {
	dir := flag.String("dir", analyst.BirdDir(), "where to put the files")
	flag.Parse()
	if err := fetch(context.Background(), *dir); err != nil {
		fmt.Fprintln(os.Stderr, "fetchbird:", err)
		os.Exit(1)
	}
	fmt.Println("BIRD mini-dev slice in", *dir)
}

func fetch(ctx context.Context, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	files := analyst.BirdFiles()
	if name := analyst.BirdQuestionsFile; !fresh(dir, name, files[name]) {
		if err := download(ctx, questionsURL, dir, name, files[name]); err != nil {
			return err
		}
	}
	var z *zip.Reader
	for name, sum := range files {
		if name == analyst.BirdQuestionsFile || fresh(dir, name, sum) {
			continue
		}
		if z == nil {
			var err error
			if z, err = zip.NewReader(&ranged{ctx: ctx, url: zipURL}, zipSize); err != nil {
				return fmt.Errorf("reading %s: %w", zipURL, err)
			}
		}
		if err := extract(z, dir, name, sum); err != nil {
			return err
		}
	}
	return nil
}

// fresh reports whether dir/name is there with the pinned hash.
func fresh(dir, name, sum string) bool {
	got, err := hashFile(filepath.Join(dir, name))
	return err == nil && got == sum
}

func download(ctx context.Context, url, dir, name, sum string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	return save(resp.Body, dir, name, sum)
}

func extract(z *zip.Reader, dir, name, sum string) error {
	entry := "minidev/MINIDEV/dev_databases/" + name[:len(name)-len(".sqlite")] + "/" + name
	f, err := z.Open(entry)
	if err != nil {
		return fmt.Errorf("%s in %s: %w", entry, zipURL, err)
	}
	defer f.Close()
	return save(f, dir, name, sum)
}

// save writes r to dir/name through a temporary file, and keeps it only if
// its hash is sum.
func save(r io.Reader, dir, name, sum string) error {
	tmp, err := os.CreateTemp(dir, name+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), r); err != nil {
		tmp.Close()
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("%s has SHA-256 %s, want %s. Upstream changed the file", name, got, sum)
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ranged reads url with HTTP range requests, so zip.NewReader reads only
// the directory and the entries it opens. It fetches whole blocks and keeps
// them, since the zip reader asks for a few KB at a time.
type ranged struct {
	ctx    context.Context
	url    string
	blocks map[int64][]byte
}

// blockSize is how much one range request fetches.
const blockSize = 1 << 20

func (r *ranged) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	for n < len(p) {
		at := off + int64(n)
		if at >= zipSize {
			return n, io.EOF
		}
		b, err := r.block(at / blockSize)
		if err != nil {
			return n, err
		}
		n += copy(p[n:], b[at%blockSize:])
	}
	return n, nil
}

func (r *ranged) block(i int64) ([]byte, error) {
	if b, ok := r.blocks[i]; ok {
		return b, nil
	}
	start := i * blockSize
	end := min(start+blockSize, zipSize) - 1
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return nil, fmt.Errorf("%s: HTTP %d for a range request", r.url, resp.StatusCode)
	}
	b := make([]byte, end-start+1)
	if _, err := io.ReadFull(resp.Body, b); err != nil {
		return nil, err
	}
	if r.blocks == nil {
		r.blocks = map[int64][]byte{}
	}
	r.blocks[i] = b
	return b, nil
}
