package agent

import "testing"

func TestParseBlobData(t *testing.T) {
	hash := BlobHash([]byte("x"))
	if h, n, ok := ParseBlobData(BlobData(hash, 12)); !ok || h != hash || n != 12 {
		t.Errorf("round trip = %s, %d, %v", h, n, ok)
	}
	for _, data := range []string{"", "aGk=", "blob:", "blob:" + hash, "blob:" + hash + ":", "blob:" + hash + ":-1", "blob:" + hash + ":x", "blob:sha256:abc:3", hash + ":3"} {
		if h, _, ok := ParseBlobData(data); ok {
			t.Errorf("%q is a reference to %s", data, h)
		}
	}
}
