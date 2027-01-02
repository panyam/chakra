"""Records what τ²-bench's own retail tools do, for TestShopMatchesTau2.

Run it from benchmarks/tau2/bridge, whose uv project has tau2 in it:

    uv run ../../../examples/voice/tau2_oracle.py
"""

import json
import pathlib

from tau2.domains.retail.data_model import RetailDB
from tau2.domains.retail.tools import RetailTools

HERE = pathlib.Path(__file__).parent / "testdata"
DB = json.loads((HERE / "db.json").read_text())


def call(name, **args):
    return {"name": name, "args": args}


def address(**who):
    return dict(who, address1="1 Main St", address2="", city="Reno", state="NV", country="USA", zip="89501")


PENDING, DELIVERED = "#W5199551", "#W9389413"
# Each list runs on a fresh shop.
CASES = {
    "lookups": [
        call("find_user_id_by_name_zip", first_name="FATIMA", last_name="johnson", zip="78712"),
        call("find_user_id_by_name_zip", first_name="Fatima", last_name="Johnson", zip="1"),
        call("find_user_id_by_email", email="Fatima.Johnson2300@example.com"),
        call("find_user_id_by_email", email="x@example.com"),
        call("get_user_details", user_id="x"),
        call("get_order_details", order_id="W8665881"),
        call("get_product_details", product_id="x"),
        call("get_item_details", item_id="1615379700"),
        call("get_item_details", item_id="x"),
        call("calculate", expression="(253.89 - 10) * 2 / 3"),
        call("calculate", expression="1 + x"),
    ],
    "cancel": [
        call("cancel_pending_order", order_id=PENDING, reason="because"),
        call("cancel_pending_order", order_id=DELIVERED, reason="no longer needed"),
        call("cancel_pending_order", order_id=PENDING, reason="no longer needed"),
        call("cancel_pending_order", order_id=PENDING, reason="no longer needed"),
    ],
    "cancel, paid by gift card": [call("cancel_pending_order", order_id="#W9300146", reason="ordered by mistake")],
    "two items at once": [
        call("modify_pending_order_items", order_id=PENDING, item_ids=["1615379700", "5537798301"], new_item_ids=["3613716226", "9013366374"], payment_method_id="paypal_5364164"),
        call("modify_pending_order_items", order_id=PENDING, item_ids=["3613716226"], new_item_ids=["1615379700"], payment_method_id="paypal_5364164"),
    ],
    "bad changes": [
        call("modify_pending_order_items", order_id=PENDING, item_ids=["1"], new_item_ids=["2"], payment_method_id="paypal_5364164"),
        call("modify_pending_order_items", order_id=PENDING, item_ids=["1615379700"], new_item_ids=[], payment_method_id="paypal_5364164"),
        call("modify_pending_order_items", order_id=PENDING, item_ids=["1615379700"], new_item_ids=["1615379700"], payment_method_id="paypal_5364164"),
        call("modify_pending_order_items", order_id=PENDING, item_ids=["1615379700"], new_item_ids=["9013366374"], payment_method_id="paypal_5364164"),
        call("modify_pending_order_items", order_id=PENDING, item_ids=["1615379700"], new_item_ids=["3613716226"], payment_method_id="x"),
        call("modify_pending_order_address", **address(order_id=DELIVERED)),
    ],
    "bad exchanges": [
        call("exchange_delivered_order_items", order_id=PENDING, item_ids=["1615379700"], new_item_ids=["3613716226"], payment_method_id="paypal_5364164"),
        call("exchange_delivered_order_items", order_id=DELIVERED, item_ids=["1"], new_item_ids=["2"], payment_method_id="paypal_5364164"),
        call("exchange_delivered_order_items", order_id=DELIVERED, item_ids=["4127323219"], new_item_ids=[], payment_method_id="paypal_5364164"),
        call("exchange_delivered_order_items", order_id=DELIVERED, item_ids=["4127323219"], new_item_ids=["9013366374"], payment_method_id="paypal_5364164"),
    ],
    "returns": [
        call("return_delivered_order_items", order_id=PENDING, item_ids=["1615379700"], payment_method_id="paypal_5364164"),
        call("return_delivered_order_items", order_id=DELIVERED, item_ids=["2554056026", "2554056026"], payment_method_id="paypal_5364164"),
        call("return_delivered_order_items", order_id=DELIVERED, item_ids=["2554056026"], payment_method_id="x"),
        call("return_delivered_order_items", order_id="#W3916020", item_ids=["7758198585"], payment_method_id="paypal_8194385"),
        call("return_delivered_order_items", order_id=DELIVERED, item_ids=["5047954489", "2554056026"], payment_method_id="gift_card_1675628"),
    ],
    "payment": [
        call("modify_pending_order_payment", order_id="#W4923227", payment_method_id="credit_card_8554680"),
        call("modify_pending_order_payment", order_id="#W4923227", payment_method_id="gift_card_8245350"),
        call("modify_pending_order_payment", order_id="#W9300146", payment_method_id="x"),
        call("modify_pending_order_payment", order_id=DELIVERED, payment_method_id="paypal_5364164"),
        call("modify_pending_order_payment", order_id="#W4923227", payment_method_id="credit_card_8897086"),
        call("modify_pending_order_payment", order_id="#W4923227", payment_method_id="credit_card_8897086"),
    ],
    "user address": [call("modify_user_address", **address(user_id="fatima_johnson_7581"))],
}
for path in sorted((HERE / "tasks").glob("*.json")):
    task = json.loads(path.read_text())
    CASES["task " + task["id"]] = task["expect"]


def plain(v):
    return v.model_dump(exclude_none=True) if hasattr(v, "model_dump") else v


def changed(before, after):
    return {kind: {k: v for k, v in after[kind].items() if v != before[kind][k]} for kind in ("users", "orders")}


out = []
for name, calls in CASES.items():
    db = RetailDB.model_validate(DB)
    before, tools, results = plain(db), RetailTools(db), []
    before = json.loads(json.dumps(before))
    for c in calls:
        try:
            results.append({"ok": json.loads(json.dumps(plain(getattr(tools, c["name"])(**c["args"]))))})
        except ValueError as e:
            results.append({"error": str(e)})
    out.append({"name": name, "calls": calls, "results": results, "changed": changed(before, json.loads(json.dumps(plain(db))))})
(HERE / "tau2_results.json").write_text("[\n" + ",\n".join(json.dumps(c) for c in out) + "\n]\n")
print(f"{len(out)} cases, {sum(len(c['calls']) for c in out)} calls")
