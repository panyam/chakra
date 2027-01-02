package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

//go:embed testdata/db.json
var dbJSON []byte

//go:embed testdata/policy.md
var policy string

// shop is τ²-bench's retail store, cut down to the customers in the tasks. Its
// tools do what τ²-bench's own do, mistakes included, and TestShopMatchesTau2
// checks that.
type shop struct {
	mu      sync.Mutex
	db      shopDB
	changes []agent.ToolCall
	// lookups is what the other tools returned, one line for each call.
	lookups []string
}

type shopDB struct {
	Users    map[string]*user    `json:"users"`
	Orders   map[string]*order   `json:"orders"`
	Products map[string]*product `json:"products"`
}

type user struct {
	UserID string `json:"user_id"`
	Name   struct {
		First string `json:"first_name"`
		Last  string `json:"last_name"`
	} `json:"name"`
	Address        address                   `json:"address"`
	Email          string                    `json:"email"`
	PaymentMethods map[string]*paymentMethod `json:"payment_methods"`
	Orders         []string                  `json:"orders"`
}

type paymentMethod struct {
	Source   string   `json:"source"`
	ID       string   `json:"id"`
	Brand    string   `json:"brand,omitempty"`
	LastFour string   `json:"last_four,omitempty"`
	Balance  *float64 `json:"balance,omitempty"`
}

// spend takes amount off a gift card. Other methods have no balance.
func (p *paymentMethod) spend(amount float64) {
	if p.Balance != nil {
		left := cents(*p.Balance - amount)
		p.Balance = &left
	}
}

func (p *paymentMethod) covers(amount float64) bool { return p.Balance == nil || *p.Balance >= amount }

type address struct {
	Address1 string `json:"address1"`
	Address2 string `json:"address2"`
	City     string `json:"city"`
	Country  string `json:"country"`
	State    string `json:"state"`
	Zip      string `json:"zip"`
}

type order struct {
	OrderID                 string           `json:"order_id"`
	UserID                  string           `json:"user_id"`
	Address                 address          `json:"address"`
	Items                   []*orderItem     `json:"items"`
	Status                  string           `json:"status"`
	Fulfillments            []map[string]any `json:"fulfillments"`
	PaymentHistory          []payment        `json:"payment_history"`
	CancelReason            string           `json:"cancel_reason,omitempty"`
	ExchangeItems           []string         `json:"exchange_items,omitempty"`
	ExchangeNewItems        []string         `json:"exchange_new_items,omitempty"`
	ExchangePaymentMethodID string           `json:"exchange_payment_method_id,omitempty"`
	ExchangePriceDifference *float64         `json:"exchange_price_difference,omitempty"`
	ReturnItems             []string         `json:"return_items,omitempty"`
	ReturnPaymentMethodID   string           `json:"return_payment_method_id,omitempty"`
}

type orderItem struct {
	Name      string            `json:"name"`
	ProductID string            `json:"product_id"`
	ItemID    string            `json:"item_id"`
	Price     float64           `json:"price"`
	Options   map[string]string `json:"options"`
}

type payment struct {
	Type   string  `json:"transaction_type"`
	Amount float64 `json:"amount"`
	Method string  `json:"payment_method_id"`
}

type product struct {
	Name      string              `json:"name"`
	ProductID string              `json:"product_id"`
	Variants  map[string]*variant `json:"variants"`
}

type variant struct {
	ItemID    string            `json:"item_id"`
	Options   map[string]string `json:"options"`
	Available bool              `json:"available"`
	Price     float64           `json:"price"`
}

func newShop() (*shop, error) {
	s := &shop{}
	if err := json.Unmarshal(dbJSON, &s.db); err != nil {
		return nil, fmt.Errorf("the shop's data: %w", err)
	}
	return s, nil
}

// args has every argument of every tool. Each tool's schema picks its own.
type args struct {
	FirstName       string   `json:"first_name"`
	LastName        string   `json:"last_name"`
	Email           string   `json:"email"`
	UserID          string   `json:"user_id"`
	OrderID         string   `json:"order_id"`
	ProductID       string   `json:"product_id"`
	ItemID          string   `json:"item_id"`
	ItemIDs         []string `json:"item_ids"`
	NewItemIDs      []string `json:"new_item_ids"`
	PaymentMethodID string   `json:"payment_method_id"`
	Reason          string   `json:"reason"`
	Expression      string   `json:"expression"`
	Summary         string   `json:"summary"`
	address
}

// argNotes describes the arguments to the model, in τ²-bench's words.
var argNotes = map[string]string{
	"first_name":        "The first name of the customer, such as 'John'.",
	"last_name":         "The last name of the customer, such as 'Doe'.",
	"email":             "The email of the user, such as 'something@example.com'.",
	"user_id":           "The user id, such as 'sara_doe_496'.",
	"order_id":          "The order id, such as '#W0000000'. Be careful there is a '#' symbol at the beginning of the order id.",
	"product_id":        "The product id, such as '6086499569'. Be careful the product id is different from the item id.",
	"item_id":           "The item id, such as '6086499569'. Be careful the item id is different from the product id.",
	"item_ids":          "The item ids to change, each such as '1008292230'. There could be duplicate items in the list.",
	"new_item_ids":      "The item ids to change to, each such as '1008292230'. Each new item id should match the item id in the same position and be of the same product.",
	"payment_method_id": "The payment method id, such as 'gift_card_0000000' or 'credit_card_0000000'. These can be looked up from the user or order details.",
	"reason":            "The reason for cancellation, which should be either 'no longer needed' or 'ordered by mistake'.",
	"expression":        "The expression to calculate, such as '2 + 2'. It can have numbers, +, -, *, /, parentheses and spaces.",
	"summary":           "A summary of the user's issue.",
	"address1":          "The first line of the address, such as '123 Main St'.",
	"address2":          "The second line of the address, such as 'Apt 1' or ''.",
	"city":              "The city, such as 'San Francisco'.",
	"state":             "The state, such as 'CA'.",
	"country":           "The country, such as 'USA'.",
	"zip":               "The zip code, such as '12345'.",
}

type shopTool struct {
	name, about string
	write       bool
	args        string
	do          func(*shop, args) (any, error)
}

const askFirst = " Explain the detail and ask for explicit user confirmation first."

var shopTools = []shopTool{
	{"find_user_id_by_email", "Find user id by email.", false, "email", (*shop).findByEmail},
	{"find_user_id_by_name_zip", "Find user id by first name, last name, and zip code. Use it when the user can't be found by email, or can't remember it.", false, "first_name last_name zip", (*shop).findByName},
	{"get_user_details", "Get the details of a user, including their orders.", false, "user_id", func(s *shop, a args) (any, error) { return s.user(a.UserID) }},
	{"get_order_details", "Get the status and details of an order.", false, "order_id", func(s *shop, a args) (any, error) { return s.order(a.OrderID) }},
	{"get_product_details", "Get the inventory details of a product.", false, "product_id", func(s *shop, a args) (any, error) { return find(s.db.Products, a.ProductID, "Product") }},
	{"get_item_details", "Get the inventory details of an item.", false, "item_id", (*shop).item},
	{"list_all_product_types", "List the name and product id of all product types. Each product type has a variety of items with unique item ids and options.", false, "", (*shop).productTypes},
	{"calculate", "Calculate the result of a mathematical expression.", false, "expression", func(_ *shop, a args) (any, error) { return calculate(a.Expression) }},
	{"cancel_pending_order", "Cancel a pending order. An order that is already processed or delivered can't be cancelled. The payment is refunded, to a gift card at once and otherwise in 5 to 7 business days." + askFirst, true, "order_id reason", (*shop).cancel},
	{"modify_pending_order_address", "Modify the shipping address of a pending order." + askFirst, true, "order_id address1 address2 city state country zip", (*shop).modifyAddress},
	{"modify_pending_order_items", "Modify items in a pending order to new items of the same product type. This can only be called once for an order." + askFirst, true, "order_id item_ids new_item_ids payment_method_id", (*shop).modifyItems},
	{"modify_pending_order_payment", "Modify the payment method of a pending order." + askFirst, true, "order_id payment_method_id", (*shop).modifyPayment},
	{"modify_user_address", "Modify the default address of a user." + askFirst, true, "user_id address1 address2 city state country zip", (*shop).modifyUserAddress},
	{"return_delivered_order_items", "Return some items of a delivered order. The user gets an email about how and where to return them." + askFirst, true, "order_id item_ids payment_method_id", (*shop).returnItems},
	{"exchange_delivered_order_items", "Exchange items in a delivered order to new items of the same product type. A delivered order can be returned or exchanged only once." + askFirst, true, "order_id item_ids new_item_ids payment_method_id", (*shop).exchange},
	{"transfer_to_human_agents", "Transfer the user to a human agent, with a summary of the issue. Only do this if the user asks for a human agent, or the issue can't be solved with the policy and the tools.", false, "summary", func(*shop, args) (any, error) { return "Transfer successful", nil }},
}

// tools returns the shop as a ToolSource.
func (s *shop) tools() (agent.ToolSource, error) {
	src := agent.NewFuncSource()
	for _, t := range shopTools {
		names := strings.Fields(t.args)
		props := map[string]any{}
		for _, n := range names {
			props[n] = map[string]any{"type": "string", "description": argNotes[n]}
			if strings.HasSuffix(n, "_ids") {
				props[n] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": argNotes[n]}
			}
		}
		if err := src.AddToolFunc(core.ToolDef{
			Name: t.name, Description: t.about,
			InputSchema: map[string]any{"type": "object", "properties": props, "required": append([]string{}, names...)},
			Annotations: map[string]any{"readOnlyHint": !t.write},
		}, func(_ context.Context, given map[string]any) (*core.ToolResult, error) {
			out, err := s.call(t, given)
			if err != nil {
				return &core.ToolResult{IsError: true, Content: []core.Content{{Type: "text", Text: err.Error()}}}, nil
			}
			return &core.ToolResult{Content: []core.Content{{Type: "text", Text: out}}}, nil
		}); err != nil {
			return nil, err
		}
	}
	return src, nil
}

// call runs a tool and returns its result, as text or as JSON.
func (s *shop) call(t shopTool, given map[string]any) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := json.Marshal(given)
	if err != nil {
		return "", err
	}
	var a args
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", err
	}
	res, err := t.do(s, a)
	if err != nil {
		return "", err
	}
	out, ok := res.(string)
	if !ok {
		b, err := json.Marshal(res)
		if err != nil {
			return "", err
		}
		out = string(b)
	}
	if t.write {
		s.changes = append(s.changes, agent.ToolCall{Name: t.name, Args: core.NewRawJSON(raw)})
	} else {
		s.lookups = append(s.lookups, t.name+": "+out)
	}
	return out, nil
}

func find[T any](from map[string]*T, id, what string) (*T, error) {
	if v, ok := from[id]; ok {
		return v, nil
	}
	return nil, fmt.Errorf("%s not found", what)
}

func (s *shop) user(id string) (*user, error)   { return find(s.db.Users, id, "User") }
func (s *shop) order(id string) (*order, error) { return find(s.db.Orders, id, "Order") }
func (s *shop) method(o *order, id string) (*paymentMethod, error) {
	u, err := s.user(o.UserID)
	if err != nil {
		return nil, err
	}
	return find(u.PaymentMethods, id, "Payment method")
}

func (s *shop) findByEmail(a args) (any, error) {
	for id, u := range s.db.Users {
		if strings.EqualFold(u.Email, a.Email) {
			return id, nil
		}
	}
	return nil, fmt.Errorf("User not found")
}

func (s *shop) findByName(a args) (any, error) {
	for id, u := range s.db.Users {
		if strings.EqualFold(u.Name.First, a.FirstName) && strings.EqualFold(u.Name.Last, a.LastName) && u.Address.Zip == a.Zip {
			return id, nil
		}
	}
	return nil, fmt.Errorf("User not found")
}

func (s *shop) item(a args) (any, error) {
	for _, p := range s.db.Products {
		if v, ok := p.Variants[a.ItemID]; ok {
			return v, nil
		}
	}
	return nil, fmt.Errorf("Item not found")
}

func (s *shop) productTypes(args) (any, error) {
	out := map[string]string{}
	for id, p := range s.db.Products {
		out[p.Name] = id
	}
	return out, nil
}

func (s *shop) cancel(a args) (any, error) {
	o, err := s.order(a.OrderID)
	switch {
	case err != nil:
		return nil, err
	case o.Status != "pending":
		return nil, fmt.Errorf("Non-pending order cannot be cancelled")
	case a.Reason != "no longer needed" && a.Reason != "ordered by mistake":
		return nil, fmt.Errorf("Invalid reason")
	}
	for _, p := range slices.Clone(o.PaymentHistory) {
		m, err := s.method(o, p.Method)
		if err != nil {
			return nil, err
		}
		m.spend(-p.Amount)
		o.PaymentHistory = append(o.PaymentHistory, payment{"refund", p.Amount, p.Method})
	}
	o.Status, o.CancelReason = "cancelled", a.Reason
	return o, nil
}

func (s *shop) modifyAddress(a args) (any, error) {
	o, err := s.order(a.OrderID)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(o.Status, "pending") {
		return nil, fmt.Errorf("Non-pending order cannot be modified")
	}
	o.Address = a.address
	return o, nil
}

func (s *shop) modifyUserAddress(a args) (any, error) {
	u, err := s.user(a.UserID)
	if err != nil {
		return nil, err
	}
	u.Address = a.address
	return u, nil
}

// swap checks a list of items to change, and returns the new ones and what
// they cost on top.
func (s *shop) swap(o *order, a args, missing, uneven string, same bool) ([]*variant, float64, error) {
	if id := firstMissing(o, a.ItemIDs); id != "" {
		return nil, 0, fmt.Errorf(missing, id)
	}
	if len(a.ItemIDs) != len(a.NewItemIDs) {
		return nil, 0, fmt.Errorf("%s", uneven)
	}
	var news []*variant
	diff := 0.0
	for i, id := range a.ItemIDs {
		if id == a.NewItemIDs[i] && !same {
			return nil, 0, fmt.Errorf("The new item id should be different from the old item id")
		}
		it := o.item(id)
		p, err := find(s.db.Products, it.ProductID, "Product")
		if err != nil {
			return nil, 0, err
		}
		v, err := find(p.Variants, a.NewItemIDs[i], "Variant")
		if err != nil {
			return nil, 0, err
		}
		if !v.Available {
			return nil, 0, fmt.Errorf("New item %s not found or available", v.ItemID)
		}
		news = append(news, v)
		diff += v.Price - it.Price
	}
	return news, diff, nil
}

func (s *shop) modifyItems(a args) (any, error) {
	o, err := s.order(a.OrderID)
	if err != nil {
		return nil, err
	}
	if o.Status != "pending" {
		return nil, fmt.Errorf("Non-pending order cannot be modified")
	}
	news, diff, err := s.swap(o, a, "%s not found", "The number of items to be exchanged should match", false)
	if err != nil {
		return nil, err
	}
	m, err := s.method(o, a.PaymentMethodID)
	if err != nil {
		return nil, err
	}
	if !m.covers(diff) {
		return nil, fmt.Errorf("Insufficient gift card balance to pay for the new item")
	}
	kind := "refund"
	if diff > 0 {
		kind = "payment"
	}
	o.PaymentHistory = append(o.PaymentHistory, payment{kind, math.Abs(diff), a.PaymentMethodID})
	m.spend(diff)
	for i, id := range a.ItemIDs {
		// τ²-bench gives every item the last one's price and options.
		last := news[len(news)-1]
		it := o.item(id)
		it.ItemID, it.Price, it.Options = a.NewItemIDs[i], last.Price, last.Options
	}
	o.Status = "pending (item modified)"
	return o, nil
}

func (s *shop) exchange(a args) (any, error) {
	o, err := s.order(a.OrderID)
	if err != nil {
		return nil, err
	}
	if o.Status != "delivered" {
		return nil, fmt.Errorf("Non-delivered order cannot be exchanged")
	}
	_, diff, err := s.swap(o, a, "Number of %s not found.", "The number of items to be exchanged should match.", true)
	if err != nil {
		return nil, err
	}
	diff = cents(diff)
	m, err := s.method(o, a.PaymentMethodID)
	if err != nil {
		return nil, err
	}
	if !m.covers(diff) {
		return nil, fmt.Errorf("Insufficient gift card balance to pay for the price difference")
	}
	o.Status = "exchange requested"
	o.ExchangeItems, o.ExchangeNewItems = slices.Sorted(slices.Values(a.ItemIDs)), slices.Sorted(slices.Values(a.NewItemIDs))
	o.ExchangePaymentMethodID, o.ExchangePriceDifference = a.PaymentMethodID, &diff
	return o, nil
}

func (s *shop) returnItems(a args) (any, error) {
	o, err := s.order(a.OrderID)
	if err != nil {
		return nil, err
	}
	if o.Status != "delivered" {
		return nil, fmt.Errorf("Non-delivered order cannot be returned")
	}
	m, err := s.method(o, a.PaymentMethodID)
	if err != nil {
		return nil, err
	}
	if m.Source != "gift_card" && a.PaymentMethodID != o.PaymentHistory[0].Method {
		return nil, fmt.Errorf("Payment method should be the original payment method")
	}
	if firstMissing(o, a.ItemIDs) != "" {
		return nil, fmt.Errorf("Some item not found")
	}
	o.Status, o.ReturnItems, o.ReturnPaymentMethodID = "return requested", slices.Sorted(slices.Values(a.ItemIDs)), a.PaymentMethodID
	return o, nil
}

func (s *shop) modifyPayment(a args) (any, error) {
	o, err := s.order(a.OrderID)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(o.Status, "pending") {
		return nil, fmt.Errorf("Non-pending order cannot be modified")
	}
	m, err := s.method(o, a.PaymentMethodID)
	if err != nil {
		return nil, err
	}
	if len(o.PaymentHistory) != 1 || o.PaymentHistory[0].Type != "payment" {
		return nil, fmt.Errorf("There should be exactly one payment for a pending order")
	}
	paid := o.PaymentHistory[0]
	if paid.Method == a.PaymentMethodID {
		return nil, fmt.Errorf("The new payment method should be different from the current one")
	}
	if !m.covers(paid.Amount) {
		return nil, fmt.Errorf("Insufficient gift card balance to pay for the order")
	}
	old, err := s.method(o, paid.Method)
	if err != nil {
		return nil, err
	}
	o.PaymentHistory = append(o.PaymentHistory, payment{"payment", paid.Amount, a.PaymentMethodID}, payment{"refund", paid.Amount, paid.Method})
	m.spend(paid.Amount)
	old.spend(-paid.Amount)
	return o, nil
}

func (o *order) item(id string) *orderItem {
	return o.Items[slices.IndexFunc(o.Items, func(it *orderItem) bool { return it.ItemID == id })]
}

// firstMissing returns an id that is in ids more often than in the order, or "".
func firstMissing(o *order, ids []string) string {
	left := map[string]int{}
	for _, it := range o.Items {
		left[it.ItemID]++
	}
	for _, id := range ids {
		if left[id]--; left[id] < 0 {
			return id
		}
	}
	return ""
}

func cents(v float64) float64 { return math.Round(v*100) / 100 }

func calculate(expr string) (string, error) {
	if strings.Trim(expr, "0123456789+-*/(). ") != "" {
		return "", fmt.Errorf("Invalid characters in expression")
	}
	e, err := parser.ParseExpr(expr)
	if err != nil {
		return "", err
	}
	v, err := eval(e)
	if err != nil {
		return "", err
	}
	return strconv.FormatFloat(cents(v), 'f', -1, 64), nil
}

func eval(e ast.Expr) (float64, error) {
	switch e := e.(type) {
	case *ast.BasicLit:
		return strconv.ParseFloat(e.Value, 64)
	case *ast.ParenExpr:
		return eval(e.X)
	case *ast.UnaryExpr:
		v, err := eval(e.X)
		if e.Op == token.SUB {
			v = -v
		}
		return v, err
	case *ast.BinaryExpr:
		x, err := eval(e.X)
		if err != nil {
			return 0, err
		}
		y, err := eval(e.Y)
		if err != nil {
			return 0, err
		}
		switch e.Op {
		case token.ADD:
			return x + y, nil
		case token.SUB:
			return x - y, nil
		case token.MUL:
			return x * y, nil
		case token.QUO:
			if y == 0 {
				return 0, fmt.Errorf("division by zero")
			}
			return x / y, nil
		}
	}
	return 0, fmt.Errorf("invalid expression")
}

// lookedUp is false when the agent never got the order, most often because it
// misheard a number.
func (s *shop) lookedUp(order string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.lookups, func(l string) bool {
		return strings.HasPrefix(l, `get_order_details: {"order_id":"`+order+`"`)
	})
}

func (s *shop) facts() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.lookups, "\n")
}

// wrong lists how the shop differs from one where only want happened.
func (s *shop) wrong(want []agent.ToolCall) ([]string, error) {
	ideal, err := newShop()
	if err != nil {
		return nil, err
	}
	for _, c := range want {
		var given map[string]any
		if err := c.Args.Bind(&given); err != nil {
			return nil, err
		}
		i := slices.IndexFunc(shopTools, func(t shopTool) bool { return t.name == c.Name })
		if i < 0 {
			return nil, fmt.Errorf("no tool %q", c.Name)
		}
		if _, err := ideal.call(shopTools[i], given); err != nil {
			return nil, fmt.Errorf("the expected change fails: %w", err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	wantDB, err := leaves(ideal.db)
	if err != nil {
		return nil, err
	}
	gotDB, err := leaves(s.db)
	if err != nil {
		return nil, err
	}
	all := maps.Clone(wantDB)
	maps.Copy(all, gotDB)
	var out []string
	for _, path := range slices.Sorted(maps.Keys(all)) {
		if w, g := wantDB[path], gotDB[path]; !reflect.DeepEqual(w, g) {
			out = append(out, fmt.Sprintf("%s is %v, want %v", path, orNone(g), orNone(w)))
		}
	}
	return out, nil
}

func orNone(v any) any {
	if v == nil {
		return "not set"
	}
	return v
}

// leaves flattens v's JSON, so "orders.#W1.status" has the order's status.
func leaves(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return nil, err
	}
	out := map[string]any{}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, x := range v {
				walk(path+"."+k, x)
			}
		case []any:
			for i, x := range v {
				walk(fmt.Sprintf("%s.%d", path, i), x)
			}
		default:
			out[strings.TrimPrefix(path, ".")] = v
		}
	}
	walk("", tree)
	return out, nil
}
