package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// BlobStore keeps a run's images, audio and big tool results outside its
// message and event logs (#755). The logs refer to a blob with BlobData.
//
// Blobs belong to a run. Say two sessions read the same screenshot. Each run
// keeps its own copy, so deleting one session can't break the other, and a
// blob is found only through a run that has it. Within one run, equal bytes
// are stored once.
//
// Methods are safe for concurrent use. A missing blob is Found=false and an
// error is a storage fault, as in RunStore. Every method returns
// ErrInvalidBlobRun for an empty RunID, and GetBlob returns
// ErrInvalidBlobHash for a malformed hash. chakratest.CheckBlobStore tests an
// implementation.
type BlobStore interface {
	// PutBlob stores the bytes of Body under the run and returns their hash
	// and size. It doesn't check that the run exists. If Body fails, nothing
	// is stored.
	PutBlob(ctx context.Context, req PutBlobRequest) (PutBlobResponse, error)

	// GetBlob opens one of the run's blobs. The caller closes Body when Found.
	GetBlob(ctx context.Context, req GetBlobRequest) (GetBlobResponse, error)

	// CopyBlobs gives ToRunID every blob that FromRunID has, for a fork. The
	// copies outlive the originals. Copying twice changes nothing, so a
	// caller can retry. A run with no blobs copies nothing.
	CopyBlobs(ctx context.Context, req CopyBlobsRequest) (CopyBlobsResponse, error)

	// DeleteBlobs removes every blob of the run. A run with none is not an
	// error.
	DeleteBlobs(ctx context.Context, req DeleteBlobsRequest) (DeleteBlobsResponse, error)
}

var (
	// ErrInvalidBlobHash is a hash that BlobHash can't have returned. A store
	// checks before it builds a path or key from one.
	ErrInvalidBlobHash = errors.New("agent: invalid blob hash")

	// ErrInvalidBlobRun is a BlobStore call without a run id.
	ErrInvalidBlobRun = errors.New("agent: a blob needs a run id")
)

// PutBlobRequest is the content to store under a run.
type PutBlobRequest struct {
	RunID string
	Body  io.Reader
}

// PutBlobResponse has the stored content's BlobHash and its length in bytes.
type PutBlobResponse struct {
	Hash string
	Size int64
}

// GetBlobRequest names a blob of a run.
type GetBlobRequest struct {
	RunID string
	Hash  string
}

// GetBlobResponse has the content when Found. Body is also an io.Seeker when
// the store can seek, and a server then answers range requests from it.
type GetBlobResponse struct {
	Body  io.ReadCloser
	Size  int64
	Found bool
}

// CopyBlobsRequest names the run to copy from and the run that gets the
// copies.
type CopyBlobsRequest struct {
	FromRunID string
	ToRunID   string
}

// CopyBlobsResponse is empty today, so the method can report more later.
type CopyBlobsResponse struct{}

// DeleteBlobsRequest names the run whose blobs go.
type DeleteBlobsRequest struct {
	RunID string
}

// DeleteBlobsResponse is empty today, so the method can report more later.
type DeleteBlobsResponse struct{}

const blobHashPrefix = "sha256:"

// BlobHash returns the hash that names b in a BlobStore: "sha256:" and 64
// lowercase hex digits.
func BlobHash(b []byte) string {
	sum := sha256.Sum256(b)
	return blobHashPrefix + hex.EncodeToString(sum[:])
}

// CheckBlobHash returns ErrInvalidBlobHash unless hash has the form that
// BlobHash returns.
func CheckBlobHash(hash string) error {
	x, ok := strings.CutPrefix(hash, blobHashPrefix)
	if !ok || len(x) != 2*sha256.Size || strings.Trim(x, "0123456789abcdef") != "" {
		return fmt.Errorf("%w: %q", ErrInvalidBlobHash, hash)
	}
	return nil
}

const blobDataPrefix = "blob:"

// BlobData returns what stands in a Data field for the blob named hash:
// "blob:" and the hash. It fits where base64 goes, in Part.Data and in a tool
// result's Data and Resource.Blob, since base64 has no colon.
func BlobData(hash string) string { return blobDataPrefix + hash }

// BlobDataHash returns the hash in a Data field that BlobData wrote. ok is
// false for anything else, such as base64.
func BlobDataHash(data string) (hash string, ok bool) {
	hash, ok = strings.CutPrefix(data, blobDataPrefix)
	if !ok || CheckBlobHash(hash) != nil {
		return "", false
	}
	return hash, true
}
