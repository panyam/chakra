package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// #544: delete a web session, and its run in the store.

const (
	q544RPC         = "A `DeleteSession` RPC on `HostService`."
	q544Gone        = "A deleted session is gone from `ListWebSessions` and `Get`, including after a restart, on memory, GORM (SQLite and Postgres) and Redis."
	q544Rows        = "removing the run's messages, events and labels."
	q544Owner       = "Under `WithPrivateSessions`, a caller who is not the owner cannot delete the session."
	q544Unsupported = "A store without `RunDeleter` returns a clear unsupported error instead of silently keeping the run."
)

// webServer is a running HostService, called as plain Connect JSON.
type webServer struct {
	lab *Lab
	url string
	srv *Server
}

// startWeb runs a HostService binary on a free port.
func startWeb(l *Lab, bin string, args ...string) (*webServer, error) {
	addr, err := l.Addr()
	if err != nil {
		return nil, err
	}
	srv, err := l.Start("http://"+addr+"/", bin, append([]string{"-addr", addr}, args...)...)
	return &webServer{lab: l, url: "http://" + addr, srv: srv}, err
}

// call sends one RPC as user, and decodes its answer into out. code is "" on
// success, a Connect error code such as "not_found", or "http 404" when the
// server has no such RPC.
func (w *webServer) call(user, rpc string, in, out any) (code string, err error) {
	var header []string
	if user != "" {
		header = []string{"X-User", user}
	}
	r, err := w.lab.Post(w.url+"/chakra.web.v1.HostService/"+rpc, in, header...)
	if err != nil {
		return "", err
	}
	if r.Status == 200 {
		if out == nil {
			return "", nil
		}
		return "", json.Unmarshal([]byte(r.Body), out)
	}
	var e struct {
		Code string `json:"code"`
	}
	if json.Unmarshal([]byte(r.Body), &e) != nil || e.Code == "" {
		return fmt.Sprintf("http %d", r.Status), nil
	}
	return e.Code, nil
}

// must is call for an RPC that has to work.
func (w *webServer) must(user, rpc string, in, out any) error {
	code, err := w.call(user, rpc, in, out)
	if err == nil && code != "" {
		err = fmt.Errorf("%s fails: %s", rpc, code)
	}
	return err
}

type sessionID struct {
	SessionID string `json:"sessionId"`
}

// create makes a session for user and runs a turn in it, so its run has
// messages and events.
func (w *webServer) create(user string) (string, error) {
	var s sessionID
	if err := w.must(user, "CreateSession", struct{}{}, &s); err != nil {
		return "", err
	}
	return s.SessionID, w.must(user, "Submit", map[string]string{"sessionId": s.SessionID, "input": "hi"}, nil)
}

// roster lists user's sessions. Commit 522cf24a renamed
// ListWebSessions to ListSessions, so a server without the first name is asked
// by the second.
func (w *webServer) roster(user string) ([]string, error) {
	var old struct {
		SessionIDs []string `json:"sessionIds"`
	}
	code, err := w.call(user, "ListWebSessions", struct{}{}, &old)
	if err != nil || code == "" {
		return old.SessionIDs, err
	}
	var now struct {
		Sessions []sessionID `json:"sessions"`
	}
	if err := w.must(user, "ListSessions", struct{}{}, &now); err != nil {
		return nil, err
	}
	var ids []string
	for _, s := range now.Sessions {
		ids = append(ids, s.SessionID)
	}
	return ids, nil
}

// has fails unless the roster and GetStatus agree with want on whether user's
// session id exists.
func (w *webServer) has(user, id string, want bool) error {
	ids, err := w.roster(user)
	if err != nil {
		return err
	}
	if got := slices.Contains(ids, id); got != want {
		return fmt.Errorf("ListWebSessions has the session: %v, want %v", got, want)
	}
	code, err := w.call(user, "GetStatus", sessionID{id}, nil)
	if err != nil {
		return err
	}
	if wantCode := map[bool]string{true: "", false: "not_found"}[want]; code != wantCode {
		return fmt.Errorf("GetStatus on the session answers %q, want %q", code, wantCode)
	}
	return nil
}

// agentwebOn starts agentweb over store, with a model that always answers.
func agentwebOn(l *Lab, store string) (*webServer, error) {
	bin, err := l.Bin("agentweb", "surfaces/web", "./cmd/agentweb")
	if err != nil {
		return nil, err
	}
	model := scriptedModel([]SpecReply{Text("ok"), Text("ok"), Text("ok"), Text("ok")})
	l.stop = append(l.stop, model.Close)
	cfg := filepath.Join(l.Dir, "config.json")
	body := fmt.Sprintf(`{"model": {"baseUrl": %q, "model": "stub"}}`, model.URL)
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		return nil, err
	}
	return startWeb(l, bin, "-config", cfg, "-session-store", store)
}

// deleteOne makes two sessions, deletes the first, and checks that only it
// is gone. It returns the deleted one and the other.
func deleteOne(w *webServer) (gone, kept string, err error) {
	if gone, err = w.create(""); err != nil {
		return
	}
	if kept, err = w.create(""); err != nil {
		return
	}
	if err = w.must("", "DeleteSession", sessionID{gone}, nil); err != nil {
		return
	}
	return gone, kept, onlyGone(w, gone, kept)
}

func onlyGone(w *webServer, gone, kept string) error {
	if err := w.has("", gone, false); err != nil {
		return fmt.Errorf("the deleted session: %w", err)
	}
	if err := w.has("", kept, true); err != nil {
		return fmt.Errorf("the other session: %w", err)
	}
	return nil
}

// deleteAcrossRestart is deleteOne on store, then the same check on a new
// agentweb over that store.
func deleteAcrossRestart(l *Lab, store string) (gone, kept string, err error) {
	w, err := agentwebOn(l, store)
	if err != nil {
		return "", "", err
	}
	if gone, kept, err = deleteOne(w); err != nil {
		return
	}
	w.srv.Stop()
	if w, err = agentwebOn(l, store); err != nil {
		return
	}
	if err = onlyGone(w, gone, kept); err != nil {
		return gone, kept, fmt.Errorf("after a restart: %w", err)
	}
	w.srv.Stop()
	return
}

// redisKeys lists the keys that contain part.
func redisKeys(addr, part string) ([]string, error) {
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	pattern := "*" + part + "*"
	fmt.Fprintf(c, "*2\r\n$4\r\nKEYS\r\n$%d\r\n%s\r\n", len(pattern), pattern)
	r := bufio.NewReader(c)
	var n int
	if _, err := fmt.Fscanf(r, "*%d\r\n", &n); err != nil {
		return nil, fmt.Errorf("KEYS: %w", err)
	}
	var keys []string
	for range n {
		if _, err := r.ReadString('\n'); err != nil { // the key's length
			return nil, err
		}
		k, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		keys = append(keys, strings.TrimSpace(k))
	}
	return keys, nil
}

// multiuser starts the probe that serves several users.
func multiuser(l *Lab, args ...string) (*webServer, error) {
	bin, err := l.Probe("multiuser", "surfaces/web")
	if err != nil {
		return nil, err
	}
	return startWeb(l, bin, args...)
}

var spec544 = Spec{
	Issue: 544,
	Cases: []Case{
		{
			ID:     "delete-session-memory",
			Source: Issue(q544RPC),
			Do: func(l *Lab) error {
				w, err := agentwebOn(l, "memory")
				if err != nil {
					return err
				}
				_, _, err = deleteOne(w)
				return err
			},
		},
		{
			ID:     "gone-after-restart-sqlite",
			Source: Issue(q544Gone),
			Do: func(l *Lab) error {
				_, _, err := deleteAcrossRestart(l, "sqlite://"+filepath.Join(l.Dir, "s.db"))
				return err
			},
		},
		{
			ID:     "gone-after-restart-redis",
			Source: Issue(q544Gone),
			Do: func(l *Lab) error {
				_, err := redisDelete(l)
				return err
			},
		},
		{
			ID:     "no-rows-left-sqlite",
			Source: Issue(q544Rows),
			Do: func(l *Lab) error {
				db := filepath.Join(l.Dir, "s.db")
				gone, kept, err := deleteAcrossRestart(l, "sqlite://"+db)
				if err != nil {
					return err
				}
				bin, err := l.Probe("rows", "store/gorm")
				if err != nil {
					return err
				}
				for _, s := range []struct {
					id   string
					want bool
				}{{gone, false}, {kept, true}} {
					r, err := l.Command(".", nil, bin, db, s.id)
					if err != nil {
						return err
					}
					if r.Exit != 0 {
						return fmt.Errorf("counting rows: %s", r.Out)
					}
					if got := r.Out != ""; got != s.want {
						return fmt.Errorf("the database has rows of the session: %v, want %v: %s", got, s.want, strings.Join(strings.Fields(r.Out), " "))
					}
				}
				return nil
			},
		},
		{
			ID:     "no-keys-left-redis",
			Source: Issue(q544Rows),
			Do: func(l *Lab) error {
				left, err := redisDelete(l)
				if err == nil && len(left) > 0 {
					err = fmt.Errorf("Redis still has %s", strings.Join(left, ", "))
				}
				return err
			},
		},
		{
			// WithIdentity gives each session an owner, and only the owner
			// reaches it.
			ID:     "only-the-owner-deletes",
			Source: Issue(q544Owner),
			Do: func(l *Lab) error {
				w, err := multiuser(l, "-session-store", "memory")
				if err != nil {
					return err
				}
				id, err := w.create("alice")
				if err != nil {
					return err
				}
				code, err := w.call("bob", "DeleteSession", sessionID{id}, nil)
				if err != nil {
					return err
				}
				if code == "" || code == "unimplemented" || strings.HasPrefix(code, "http ") {
					return fmt.Errorf("bob's delete of alice's session answers %q, want a refusal", code)
				}
				if err := w.has("alice", id, true); err != nil {
					return fmt.Errorf("after bob's delete: %w", err)
				}
				if err := w.must("alice", "DeleteSession", sessionID{id}, nil); err != nil {
					return fmt.Errorf("alice's own: %w", err)
				}
				return w.has("alice", id, false)
			},
		},
		{
			// A server without the RPC answers http 404. The PR answers
			// unimplemented, which says the store can't.
			ID:     "store-that-cannot-delete",
			Source: Issue(q544Unsupported),
			Do: func(l *Lab) error {
				store := "sqlite://" + filepath.Join(l.Dir, "s.db")
				w, err := multiuser(l, "-session-store", store, "-no-delete")
				if err != nil {
					return err
				}
				id, err := w.create("alice")
				if err != nil {
					return err
				}
				code, err := w.call("alice", "DeleteSession", sessionID{id}, nil)
				if err != nil {
					return err
				}
				if code == "" || code == "not_found" || strings.HasPrefix(code, "http ") {
					return fmt.Errorf("DeleteSession answers %q, want an error about the store", code)
				}
				w.srv.Stop()
				if w, err = multiuser(l, "-session-store", store, "-no-delete"); err != nil {
					return err
				}
				return w.has("alice", id, true)
			},
		},
		{
			ID:     "close-keeps-the-run",
			Source: Guard("CloseSession drops the live App only, so the session is still in the roster and resumes"),
			Do: func(l *Lab) error {
				w, err := agentwebOn(l, "sqlite://"+filepath.Join(l.Dir, "s.db"))
				if err != nil {
					return err
				}
				id, err := w.create("")
				if err != nil {
					return err
				}
				if err := w.must("", "CloseSession", sessionID{id}, nil); err != nil {
					return err
				}
				return w.has("", id, true)
			},
		},
	},
	Fuzz: []Fuzz{
		{
			// alice and bob create and delete sessions in a random order, their
			// own and each other's, and the server restarts now and then. After
			// each step both rosters have to match owned.
			ID: "rosters",
			Do: func(l *Lab, rng *rand.Rand) (string, error) {
				store := "sqlite://" + filepath.Join(l.Dir, "s.db")
				w, err := multiuser(l, "-session-store", store)
				if err != nil {
					return "start", err
				}
				users := []string{"alice", "bob"}
				owned := map[string]string{} // the reference model: each live session's owner
				var ids, steps []string
				for range rng.IntN(8) + 4 {
					user := users[rng.IntN(2)]
					switch op := rng.IntN(6); {
					case op == 0:
						steps = append(steps, "restart")
						w.srv.Stop()
						if w, err = multiuser(l, "-session-store", store); err != nil {
							return strings.Join(steps, ", "), err
						}
					case op <= 2 || len(ids) == 0:
						steps = append(steps, fmt.Sprintf("%s creates s%d", user, len(ids)+1))
						id, err := w.create(user)
						if err != nil {
							return strings.Join(steps, ", "), err
						}
						ids, owned[id] = append(ids, id), user
					default:
						i := rng.IntN(len(ids))
						steps = append(steps, fmt.Sprintf("%s deletes s%d", user, i+1))
						code, err := w.call(user, "DeleteSession", sessionID{ids[i]}, nil)
						if err != nil {
							return strings.Join(steps, ", "), err
						}
						if owner, live := owned[ids[i]]; live && (code == "") != (owner == user) {
							return strings.Join(steps, ", "), fmt.Errorf("%s's delete of %s's session answers %q", user, owner, code)
						}
						if owned[ids[i]] == user {
							delete(owned, ids[i])
						}
					}
					for _, u := range users {
						got, err := w.roster(u)
						if err != nil {
							return strings.Join(steps, ", "), err
						}
						for i, id := range ids {
							if has, want := slices.Contains(got, id), owned[id] == u; has != want {
								return strings.Join(steps, ", "), fmt.Errorf("%s's roster has s%d: %v, want %v", u, i+1, has, want)
							}
						}
					}
				}
				return strings.Join(steps, ", "), nil
			},
		},
	},
}

// redisDelete is deleteAcrossRestart on a Redis of its own. It returns the
// keys the deleted session left.
func redisDelete(l *Lab) ([]string, error) {
	bin, err := l.Probe("miniredis", "store/redis")
	if err != nil {
		return nil, err
	}
	addr, err := l.Addr()
	if err != nil {
		return nil, err
	}
	if _, err := l.Start(addr, bin, addr); err != nil {
		return nil, err
	}
	gone, kept, err := deleteAcrossRestart(l, "redis://"+addr)
	if err != nil {
		return nil, err
	}
	if keys, err := redisKeys(addr, kept); err != nil || len(keys) == 0 {
		return nil, fmt.Errorf("Redis has no key of the other session: %v", err)
	}
	return redisKeys(addr, gone)
}
