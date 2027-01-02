package main

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/mcpkit/core"
)

// tau2_oracle.py recorded what τ²-bench's own Python tools do. Ours have to do
// the same, down to the error texts.
func TestShopMatchesTau2(t *testing.T) {
	raw, err := os.ReadFile("testdata/tau2_results.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name  string
		Calls []struct {
			Name string
			Args map[string]any
		}
		Results []struct {
			OK    any
			Error string
		}
		Changed map[string]map[string]any
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 20 {
		t.Fatalf("only %d cases", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			s, err := newShop()
			if err != nil {
				t.Fatal(err)
			}
			before := tree(t, s.db)
			for i, call := range c.Calls {
				tool := shopTools[slices.IndexFunc(shopTools, func(k shopTool) bool { return k.name == call.Name })]
				out, err := s.call(tool, call.Args)
				if c.Results[i].Error != "" {
					if err == nil || err.Error() != c.Results[i].Error {
						t.Errorf("call %d, %s: error %v, want %q", i, call.Name, err, c.Results[i].Error)
					}
					continue
				}
				if err != nil {
					t.Errorf("call %d, %s: %v", i, call.Name, err)
					continue
				}
				var got any = out
				if strings.HasPrefix(out, "{") {
					got = tree(t, json.RawMessage(out))
				}
				if !reflect.DeepEqual(got, c.Results[i].OK) {
					t.Errorf("call %d, %s:\n got %v\nwant %v", i, call.Name, got, c.Results[i].OK)
				}
			}
			after := tree(t, s.db)
			for _, kind := range []string{"users", "orders"} {
				got := map[string]any{}
				for id, v := range after[kind].(map[string]any) {
					if !reflect.DeepEqual(v, before[kind].(map[string]any)[id]) {
						got[id] = v
					}
				}
				if !reflect.DeepEqual(got, c.Changed[kind]) {
					t.Errorf("changed %s:\n got %v\nwant %v", kind, got, c.Changed[kind])
				}
			}
		})
	}
}

func tree(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWrongSaysWhatDiffers(t *testing.T) {
	s, err := newShop()
	if err != nil {
		t.Fatal(err)
	}
	move := func(line2 string) agent.ToolCall {
		return agent.ToolCall{Name: "modify_pending_order_address", Args: core.NewRawJSON([]byte(`{"order_id":"#W8665881","address1":"123 Elm Street","address2":"` + line2 + `","city":"Austin","state":"TX","country":"USA","zip":"78712"}`))}
	}
	if got, err := s.wrong(nil); err != nil || got != nil {
		t.Errorf("an untouched shop: %q %v", got, err)
	}
	got, err := s.wrong([]agent.ToolCall{move("Suite 641")})
	if want := []string{"orders.#W8665881.address.address2 is Suite 640, want Suite 641"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q %v, want %q", got, err, want)
	}
}

// No customer in the data can do this, so τ²-bench's tools have no result for it.
func TestPayingAnotherWayRefundsTheGiftCard(t *testing.T) {
	s, err := newShop()
	if err != nil {
		t.Fatal(err)
	}
	o := s.db.Orders["#W5061109"]
	o.PaymentHistory[0].Method = "gift_card_3406421"
	if _, err := s.modifyPayment(args{OrderID: o.OrderID, PaymentMethodID: "paypal_3742148"}); err != nil {
		t.Fatal(err)
	}
	if got := *s.db.Users[o.UserID].PaymentMethods["gift_card_3406421"].Balance; got != 1398.43 {
		t.Errorf("the gift card has %v, want its 79 plus the refund of 1319.43", got)
	}
}
