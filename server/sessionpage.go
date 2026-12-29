package server

import (
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"time"
)

var errBadPageToken = errors.New("page_token is not one from this server")

// compareSessions orders a list of sessions: newest UpdatedAt first, then by
// ID.
func compareSessions(a, b SessionInfo) int {
	if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}

// pageOf returns up to size of infos after token, and the token for the page
// after that. infos must be in compareSessions order. A size of zero returns
// all the rest.
//
// The token has the last session's time and id, not its position, because a
// session moves to the front of the list when someone uses it. A position
// would then repeat a session on the next page.
func pageOf(infos []SessionInfo, size int, token string) (page []SessionInfo, next string, err error) {
	if token != "" {
		last, err := decodePageToken(token)
		if err != nil {
			return nil, "", err
		}
		i := slices.IndexFunc(infos, func(s SessionInfo) bool { return compareSessions(s, last) > 0 })
		if i < 0 {
			return nil, "", nil
		}
		infos = infos[i:]
	}
	if size <= 0 || len(infos) <= size {
		return infos, "", nil
	}
	return infos[:size], encodePageToken(infos[size-1]), nil
}

func encodePageToken(last SessionInfo) string {
	return base64.RawURLEncoding.EncodeToString([]byte(last.UpdatedAt.Format(time.RFC3339Nano) + " " + last.ID))
}

func decodePageToken(token string) (SessionInfo, error) {
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return SessionInfo{}, errBadPageToken
	}
	at, id, _ := strings.Cut(string(b), " ")
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return SessionInfo{}, errBadPageToken
	}
	return SessionInfo{ID: id, UpdatedAt: t}, nil
}
