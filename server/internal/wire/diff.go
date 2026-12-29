package wire

import (
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/panyam/chakra/host"
)

// Diff says how two events differ, and is empty when a client can't tell them
// apart. It is for tests.
func Diff(got, want host.HostEvent) string {
	g, err := Canonical(got)
	if err != nil {
		return "got: " + err.Error()
	}
	w, err := Canonical(want)
	if err != nil {
		return "want: " + err.Error()
	}
	if reflect.DeepEqual(g, w) {
		return ""
	}
	return fmt.Sprintf("a %s event changed on the way\n got %v\nwant %v", want.Kind, g, w)
}

// Canonical is v's JSON with every empty value left out and every time in
// UTC, since the messages keep neither.
func Canonical(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return prune(out), nil
}

func prune(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			if e = prune(e); e == nil {
				delete(v, k)
			} else {
				v[k] = e
			}
		}
		if len(v) == 0 {
			return nil
		}
	case []any:
		for i := range v {
			v[i] = prune(v[i])
		}
		if len(v) == 0 {
			return nil
		}
	case string:
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			if t.IsZero() {
				return nil
			}
			return t.UTC().Format(time.RFC3339Nano)
		}
		if v == "" {
			return nil
		}
	case bool:
		if !v {
			return nil
		}
	case float64:
		if v == 0 {
			return nil
		}
	}
	return v
}
