package surfaces

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Merge keeps every field that only one side sets, whichever side it is. A new
// field of WorkspaceFile or ExecFile that Merge forgets fails here.
func TestMergeKeepsEveryField(t *testing.T) {
	full := WorkspaceFile{}
	fill(t, reflect.ValueOf(&full).Elem())
	for name, got := range map[string]*WorkspaceFile{"under nothing": full.Merge(&WorkspaceFile{}), "over nothing": (&WorkspaceFile{}).Merge(&full), "over nil": (*WorkspaceFile)(nil).Merge(&full)} {
		a, _ := json.Marshal(full)
		b, _ := json.Marshal(got)
		if string(a) != string(b) {
			t.Errorf("%s:\n got %s\nwant %s", name, b, a)
		}
	}
}

// Every key of the file can be dropped.
func TestWithoutKnowsEveryKey(t *testing.T) {
	full := WorkspaceFile{}
	fill(t, reflect.ValueOf(&full).Elem())
	ty := reflect.TypeOf(full)
	for i := range ty.NumField() {
		key, _, _ := strings.Cut(ty.Field(i).Tag.Get("json"), ",")
		out, had, err := full.Without(key)
		if err != nil || !had {
			t.Errorf("Without(%q): had %v, err %v", key, had, err)
			continue
		}
		if !reflect.ValueOf(*out).Field(i).IsZero() {
			t.Errorf("Without(%q) left it set", key)
		}
	}
	for _, key := range []string{"commands", "shell", "formatters", "checks"} {
		if _, had, err := full.Without(key); err != nil || !had || full.Exec.Shell == nil || len(full.Exec.Checks) == 0 {
			t.Errorf("Without(%q): had %v, err %v, and the original is %+v", key, had, err, full.Exec)
		}
	}
	if _, _, err := full.Without("nope"); err == nil {
		t.Error("an unknown key was accepted")
	}
}

// fill sets every exported field of v to something that isn't zero.
func fill(t *testing.T, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(t, v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Field(i).CanSet() {
				fill(t, v.Field(i))
			}
		}
	case reflect.Slice:
		if v.Type() == reflect.TypeOf(json.RawMessage(nil)) {
			v.Set(reflect.ValueOf(json.RawMessage(`{"off":true}`)))
			return
		}
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(t, v.Index(0))
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	}
}
