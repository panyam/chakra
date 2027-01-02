package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

//go:embed testdata/db.json
var dbJSON []byte

//go:embed testdata/policy.md
var policy string

// shop is τ²-bench's retail store, with the tools that the tasks here need.
type shop struct {
	mu sync.Mutex
	db struct {
		Users  map[string]user  `json:"users"`
		Orders map[string]order `json:"orders"`
	}
	changes []agent.ToolCall
	// lookups is what the other tools returned, one line for each call.
	lookups []string
}

type user struct {
	UserID string `json:"user_id"`
	Name   struct {
		First string `json:"first_name"`
		Last  string `json:"last_name"`
	} `json:"name"`
	Address        address                   `json:"address"`
	Email          string                    `json:"email"`
	PaymentMethods map[string]map[string]any `json:"payment_methods"`
	Orders         []string                  `json:"orders"`
}

type address struct {
	Address1 string `json:"address1"`
	Address2 string `json:"address2"`
	City     string `json:"city"`
	Country  string `json:"country"`
	State    string `json:"state"`
	Zip      string `json:"zip"`
}

type order struct {
	OrderID string  `json:"order_id"`
	UserID  string  `json:"user_id"`
	Address address `json:"address"`
	Items   []struct {
		Name      string            `json:"name"`
		ProductID string            `json:"product_id"`
		ItemID    string            `json:"item_id"`
		Price     float64           `json:"price"`
		Options   map[string]string `json:"options"`
	} `json:"items"`
	Status         string           `json:"status"`
	Fulfillments   []map[string]any `json:"fulfillments"`
	PaymentHistory []struct {
		Type   string  `json:"transaction_type"`
		Amount float64 `json:"amount"`
		Method string  `json:"payment_method_id"`
	} `json:"payment_history"`
	ReturnItems  []string `json:"return_items,omitempty"`
	ReturnMethod string   `json:"return_payment_method_id,omitempty"`
}

func newShop() (*shop, error) {
	s := &shop{}
	if err := json.Unmarshal(dbJSON, &s.db); err != nil {
		return nil, fmt.Errorf("the shop's data: %w", err)
	}
	return s, nil
}

const orderNote = "The order id, such as '#W0000000'. It starts with a '#'."

// tools returns the shop as a ToolSource. The names, arguments and errors are
// τ²-bench's.
func (s *shop) tools() (agent.ToolSource, error) {
	src := agent.NewFuncSource()
	var failed error
	add := func(name, about string, write bool, props map[string]string, fn func(map[string]any) (any, error)) {
		schema := map[string]any{"type": "object", "properties": map[string]any{}, "required": []string{}}
		for arg, note := range props {
			p := map[string]any{"type": "string", "description": note}
			if arg == "item_ids" {
				p = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": note}
			}
			schema["properties"].(map[string]any)[arg] = p
			schema["required"] = append(schema["required"].([]string), arg)
		}
		slices.Sort(schema["required"].([]string))
		def := core.ToolDef{Name: name, Description: about, InputSchema: schema, Annotations: map[string]any{"readOnlyHint": !write}}
		err := src.AddToolFunc(def, func(_ context.Context, args map[string]any) (*core.ToolResult, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			out, err := fn(args)
			if err != nil {
				return &core.ToolResult{IsError: true, Content: []core.Content{{Type: "text", Text: err.Error()}}}, nil
			}
			raw, err := json.Marshal(out)
			if err != nil {
				return nil, err
			}
			if write {
				given, err := json.Marshal(args)
				if err != nil {
					return nil, err
				}
				s.changes = append(s.changes, agent.ToolCall{Name: name, Args: core.NewRawJSON(given)})
			} else {
				s.lookups = append(s.lookups, name+": "+string(raw))
			}
			return &core.ToolResult{Content: []core.Content{{Type: "text", Text: string(raw)}}}, nil
		})
		if failed == nil {
			failed = err
		}
	}

	add("find_user_id_by_name_zip", "Find a user id by first name, last name and zip code.", false,
		map[string]string{"first_name": "The first name.", "last_name": "The last name.", "zip": "The zip code, such as '12345'."},
		func(a map[string]any) (any, error) {
			for id, u := range s.db.Users {
				if strings.EqualFold(u.Name.First, str(a, "first_name")) && strings.EqualFold(u.Name.Last, str(a, "last_name")) && u.Address.Zip == str(a, "zip") {
					return id, nil
				}
			}
			return nil, fmt.Errorf("User not found")
		})
	add("get_user_details", "Get a user's details, their orders included.", false, map[string]string{"user_id": "The user id, such as 'sara_doe_496'."},
		func(a map[string]any) (any, error) {
			u, ok := s.db.Users[str(a, "user_id")]
			if !ok {
				return nil, fmt.Errorf("User not found")
			}
			return u, nil
		})
	add("get_order_details", "Get an order's status and details.", false, map[string]string{"order_id": orderNote},
		func(a map[string]any) (any, error) { return s.order(a) })
	add("modify_pending_order_address", "Change the delivery address of a pending order. Explain the change and get the user's explicit agreement first.", true,
		map[string]string{"order_id": orderNote, "address1": "The first line, such as '123 Main St'.", "address2": "The second line, such as 'Apt 1', or ''.", "city": "The city.", "state": "The state, such as 'CA'.", "country": "The country, such as 'USA'.", "zip": "The zip code, such as '12345'."},
		func(a map[string]any) (any, error) {
			o, err := s.order(a)
			if err != nil {
				return nil, err
			}
			if !strings.Contains(o.Status, "pending") {
				return nil, fmt.Errorf("Non-pending order cannot be modified")
			}
			o.Address = address{Address1: str(a, "address1"), Address2: str(a, "address2"), City: str(a, "city"), State: str(a, "state"), Country: str(a, "country"), Zip: str(a, "zip")}
			s.db.Orders[o.OrderID] = o
			return o, nil
		})
	add("return_delivered_order_items", "Return items of a delivered order. Explain the return and get the user's explicit agreement first.", true,
		map[string]string{"order_id": orderNote, "item_ids": "The item ids to return, such as '1008292230'.", "payment_method_id": "Where the refund goes, such as 'credit_card_0000000'. The user or order details have it."},
		func(a map[string]any) (any, error) {
			o, err := s.order(a)
			if err != nil {
				return nil, err
			}
			if o.Status != "delivered" {
				return nil, fmt.Errorf("Non-delivered order cannot be returned")
			}
			method, ok := s.db.Users[o.UserID].PaymentMethods[str(a, "payment_method_id")]
			if !ok {
				return nil, fmt.Errorf("Payment method not found")
			}
			if method["source"] != "gift_card" && str(a, "payment_method_id") != o.PaymentHistory[0].Method {
				return nil, fmt.Errorf("Payment method should be the original payment method")
			}
			left := map[string]int{}
			for _, it := range o.Items {
				left[it.ItemID]++
			}
			items := strs(a, "item_ids")
			for _, id := range items {
				if left[id]--; left[id] < 0 {
					return nil, fmt.Errorf("Some item not found")
				}
			}
			slices.Sort(items)
			o.Status, o.ReturnItems, o.ReturnMethod = "return requested", items, str(a, "payment_method_id")
			s.db.Orders[o.OrderID] = o
			return o, nil
		})
	return src, failed
}

func (s *shop) order(a map[string]any) (order, error) {
	o, ok := s.db.Orders[str(a, "order_id")]
	if !ok {
		return o, fmt.Errorf("Order not found")
	}
	return o, nil
}

func (s *shop) facts() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.lookups, "\n")
}

// matches reports whether the shop ended up as it would after want alone.
func (s *shop) matches(want agent.ToolCall) (bool, error) {
	ideal, err := newShop()
	if err != nil {
		return false, err
	}
	src, err := ideal.tools()
	if err != nil {
		return false, err
	}
	var args map[string]any
	if err := want.Args.Bind(&args); err != nil {
		return false, err
	}
	res, err := src.Call(context.Background(), want.Name, args)
	if err != nil {
		return false, err
	}
	if res.IsError {
		return false, fmt.Errorf("the expected change fails: %s", res.Content[0].Text)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return reflect.DeepEqual(s.db, ideal.db), nil
}

func str(a map[string]any, key string) string { v, _ := a[key].(string); return v }

func strs(a map[string]any, key string) []string {
	list, _ := a[key].([]any)
	out := make([]string, 0, len(list))
	for _, v := range list {
		id, _ := v.(string)
		out = append(out, id)
	}
	return out
}
