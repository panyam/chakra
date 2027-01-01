package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
)

// node is one component on the screen.
type node struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Props    map[string]any `json:"props,omitempty"`
	Children []*node        `json:"children,omitempty"`
}

func (n *node) clone() *node {
	c := &node{ID: n.ID, Type: n.Type, Props: maps.Clone(n.Props)}
	for _, k := range n.Children {
		c.Children = append(c.Children, k.clone())
	}
	return c
}

// find returns the node called id and its parent. The parent is nil for n
// itself.
func (n *node) find(id string) (found, parent *node) {
	if n.ID == id {
		return n, nil
	}
	for _, k := range n.Children {
		if f, p := k.find(id); f != nil {
			if p == nil {
				p = n
			}
			return f, p
		}
	}
	return nil, nil
}

func (n *node) index(id string) int {
	return slices.IndexFunc(n.Children, func(k *node) bool { return k.ID == id })
}

// The four edits, by the name of the tool that makes each one. An edit's
// fields beyond Op and ID depend on its op.
const (
	opAdd    = "add_component"
	opMove   = "move_component"
	opSet    = "set_prop"
	opRemove = "remove_component"
)

// edit is one change to the tree, by the agent or by the user.
type edit struct {
	Op string `json:"op"`
	// ID is the component the edit changes. An add gives the new one's id.
	ID string `json:"id"`
	// Parent and After place the component, for an add or a move. After is
	// the sibling it goes after, first for the front, and empty for the end.
	// A sibling's id still points at the right place after someone else's
	// edit, and an index may not.
	Parent string `json:"parent,omitempty"`
	After  string `json:"after,omitempty"`
	// Type and Props describe an added component.
	Type  string         `json:"type,omitempty"`
	Props map[string]any `json:"props,omitempty"`
	// Prop and Value are what a set_prop sets.
	Prop  string `json:"prop,omitempty"`
	Value any    `json:"value,omitempty"`
	// Base is the version the agent's edit was written for. The user's own
	// edits apply to whatever is there.
	Base string `json:"base_version,omitempty"`
}

// front is the After value that puts a component before its siblings.
const front = "first"

func (e edit) String() string {
	place := func() string {
		switch e.After {
		case "":
			return "to the end of " + e.Parent
		case front:
			return "to the front of " + e.Parent
		}
		return fmt.Sprintf("to %s, after %s", e.Parent, e.After)
	}
	switch e.Op {
	case opAdd:
		return fmt.Sprintf("add %s %s %s", e.Type, e.ID, place())
	case opMove:
		return fmt.Sprintf("move %s %s", e.ID, place())
	case opSet:
		v, _ := json.Marshal(e.Value)
		return fmt.Sprintf("set %s.%s to %s", e.ID, e.Prop, v)
	}
	return "remove " + e.ID
}

// doc is the screen the user and the agent share. It is safe for concurrent
// use.
type doc struct {
	mu   sync.Mutex
	root *node
	// versions holds the version after each change, and the first version
	// before any. changes[i] leads from versions[i] to versions[i+1].
	versions []string
	changes  []agent.DocChange
	// asked is how many changes there were at the user's latest request.
	asked int
	// changed runs after each edit that applied, outside the lock.
	changed func()
}

func newDoc() *doc {
	d := &doc{root: &node{ID: "screen", Type: rootType, Props: map[string]any{"title": "Untitled"}}}
	d.newVersion()
	return d
}

// newVersion adds a version. Its random end keeps a model from guessing it.
func (d *doc) newVersion() {
	d.versions = append(d.versions, fmt.Sprintf("%d-%s", len(d.versions), rand.Text()[:4]))
}

// ChangesSince implements agent.SharedDoc.
func (d *doc) ChangesSince(_ context.Context, version string) (string, []agent.DocChange, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	i := slices.Index(d.versions, version)
	if i < 0 {
		return "", nil, agent.ErrUnknownDocVersion
	}
	changes := slices.Clone(d.changes[i:])
	for j := range changes {
		changes[j].AfterRequest = i+j >= d.asked
	}
	return d.versions[len(d.versions)-1], changes, nil
}

// requested marks the moment the user asked the agent for something. Changes
// from here on are newer than the request.
func (d *doc) requested() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked = len(d.changes)
}

// touches lists the keys e changes. A removal takes everything inside the
// component with it, so it touches all of that.
func (d *doc) touches(e edit) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.root.touches(e)
}

func (n *node) touches(e edit) []string {
	switch e.Op {
	case opSet:
		return []string{e.ID + "." + e.Prop}
	case opMove:
		return []string{e.ID + ".place"}
	}
	keys := []string{e.ID}
	if target, _ := n.find(e.ID); target != nil && e.Op == opRemove {
		for _, k := range target.Children {
			keys = append(keys, n.touches(edit{Op: opRemove, ID: k.ID})...)
		}
	}
	return keys
}

// snapshot is a copy of the tree.
func (d *doc) snapshot() *node {
	root, _ := d.read()
	return root
}

// read is a copy of the tree, and its version.
func (d *doc) read() (*node, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.root.clone(), d.versions[len(d.versions)-1]
}

// byUser is the author of the edits made by hand.
const byUser = "the user"

// apply checks e against the tree and the catalog, then makes the change. A
// refused edit changes nothing. With a Base, e applies only to that version.
func (d *doc) apply(by string, e edit) error {
	err := d.change(by, e)
	if err == nil && d.changed != nil {
		d.changed()
	}
	return err
}

func (d *doc) change(by string, e edit) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e.Base != "" && e.Base != d.versions[len(d.versions)-1] {
		return agent.ErrDocMoved
	}
	// What a removal touches is gone once it has applied.
	keys := d.root.touches(e)
	if err := d.root.apply(e); err != nil {
		return err
	}
	d.changes = append(d.changes, agent.DocChange{By: by, Touched: keys, Text: e.String()})
	d.newVersion()
	return nil
}

var goodID = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

func (n *node) apply(e edit) error {
	if e.Op == opAdd {
		return n.add(e)
	}
	target, parent := n.find(e.ID)
	if target == nil {
		return fmt.Errorf("no component has the id %q", e.ID)
	}
	if e.Op == opSet {
		v, err := checkValue(target.Type, e.Prop, e.Value)
		if err != nil {
			return err
		}
		if target.Props == nil {
			target.Props = map[string]any{}
		}
		target.Props[e.Prop] = v
		return nil
	}
	if parent == nil {
		return fmt.Errorf("the %s can't be moved or removed", rootType)
	}
	switch e.Op {
	case opMove:
		if inside, _ := target.find(e.Parent); inside != nil {
			return fmt.Errorf("%s can't move into itself", e.ID)
		}
		if e.After == e.ID {
			return fmt.Errorf("%s can't go after itself", e.ID)
		}
		to, err := n.place(e)
		if err != nil {
			return err
		}
		parent.Children = slices.Delete(parent.Children, parent.index(e.ID), parent.index(e.ID)+1)
		to.insert(target, e.After)
	case opRemove:
		i := parent.index(e.ID)
		parent.Children = slices.Delete(parent.Children, i, i+1)
	default:
		return fmt.Errorf("unknown edit %q", e.Op)
	}
	return nil
}

func (n *node) add(e edit) error {
	if !slices.Contains(addable(), e.Type) {
		return fmt.Errorf("the catalog has no %q to add. It has %s", e.Type, strings.Join(addable(), ", "))
	}
	if !goodID.MatchString(e.ID) || e.ID == front {
		return fmt.Errorf("%q can't be an id. Use lowercase letters, digits, - and _, such as save-button", e.ID)
	}
	if taken, _ := n.find(e.ID); taken != nil {
		return fmt.Errorf("the id %q is taken by a %s", e.ID, taken.Type)
	}
	props, err := checkProps(e.Type, e.Props)
	if err != nil {
		return err
	}
	to, err := n.place(e)
	if err != nil {
		return err
	}
	to.insert(&node{ID: e.ID, Type: e.Type, Props: props}, e.After)
	return nil
}

// place checks where e puts its component, and returns the new parent.
func (n *node) place(e edit) (*node, error) {
	to, _ := n.find(e.Parent)
	switch {
	case to == nil:
		return nil, fmt.Errorf("no component has the id %q, so it can't be the parent", e.Parent)
	case !catalog[to.Type].container:
		return nil, fmt.Errorf("%s is a %s, which holds no other components", e.Parent, to.Type)
	case e.After != "" && e.After != front && to.index(e.After) < 0:
		return nil, fmt.Errorf("%s isn't a child of %s, so nothing can go after it there", e.After, e.Parent)
	}
	return to, nil
}

func (n *node) insert(k *node, after string) {
	i := len(n.Children)
	switch after {
	case "":
	case front:
		i = 0
	default:
		i = n.index(after) + 1
	}
	n.Children = slices.Insert(n.Children, i, k)
}
