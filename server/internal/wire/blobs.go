package wire

import (
	"net/url"

	"github.com/panyam/chakra/server/gen/go/chakra/web/v1/webv1connect"
)

// BlobPath is where a GET returns one of a session's images or files, with the
// blob's hash after it. It is under the RPCs' path.
const BlobPath = "/" + webv1connect.HostServiceName + "/blobs/"

// BlobURL is the path and query of a session's blob, as mimeType. An empty
// sessionID is the default session.
func BlobURL(sessionID, hash, mimeType string) string {
	q := url.Values{}
	if sessionID != "" {
		q.Set("session_id", sessionID)
	}
	if mimeType != "" {
		q.Set("type", mimeType)
	}
	u := BlobPath + url.PathEscape(hash)
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}
