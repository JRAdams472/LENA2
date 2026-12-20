#!/usr/bin/env python3
"""Seed household-recipe demo states for the LEN-257 mobile walk.

Run AFTER seed_demo.py against the lena2shots stack. Idempotent by name.
Creates, as the household MEMBER (e2e-user-3):
  - "Member's Weeknight Stir-Fry"  — private, slotted into the meal plan
  - "Grandma's Dumpling Soup"      — submitted, pending review
  - "Quick Microwave Nachos"       — submitted then rejected with a reason
"""
import json
import os
import urllib.request

API = os.environ.get("DEMO_API", "http://localhost/graphql")
ISSUER = os.environ.get("DEMO_ISSUER", "http://localhost:8085")


def token(sub, email, name):
    url = f"{ISSUER}/token?sub={sub}&email={email}&name={name.replace(' ', '%20')}"
    return json.load(urllib.request.urlopen(url))["id_token"]


def gql(tok, query, variables=None, soft=False):
    req = urllib.request.Request(
        API,
        data=json.dumps({"query": query, "variables": variables or {}}).encode(),
        headers={
            "Content-Type": "application/json",
            "Authorization": f"Bearer {tok}",
        },
    )
    res = json.load(urllib.request.urlopen(req))
    if res.get("errors") and not soft:
        raise RuntimeError(f"GraphQL error: {res['errors']} in {query[:80]}")
    return res.get("data") or {}


ADMIN = token("e2e-user-1", "e2e@example.com", "E2E User")
MEMBER = token("e2e-user-3", "e2e-member@example.com", "E2E Member")

# Reuse seeded catalog items for the recipe lines.
items = {}
page = gql(
    MEMBER,
    "query { items(page:1,pageSize:50,search:\"chicken\") { items { id name } } }",
)
for hit in page["items"]["items"]:
    items[hit["name"]] = hit["id"]
chicken = next(iter(items.values()), None)
if not chicken:
    raise SystemExit("no catalog items found — run seed_demo.py first")


def item_line(qty, unit):
    return {"itemId": chicken, "quantity": qty, "unit": unit}


def find_recipe(name):
    data = gql(
        MEMBER,
        "query($s:String){ recipes(page:1,pageSize:20,search:$s){ items { id name householdId status } } }",
        {"s": name},
    )
    for r in data["recipes"]["items"]:
        if r["name"] == name:
            return r
    return None


def create_member_recipe(name, description):
    hit = find_recipe(name)
    if hit:
        print("recipe exists:", name)
        return hit
    rec = gql(
        MEMBER,
        "mutation($input: CreateRecipeInput!) { createRecipe(input: $input) { id name householdId status } }",
        {
            "input": {
                "name": name,
                "description": description,
                "servings": 2,
                "prepTimeMinutes": 10,
                "cookTimeMinutes": 15,
                "items": [item_line(1, "lb")],
                "steps": [
                    {"stepNumber": 1, "instruction": "Prep the ingredients."},
                    {"stepNumber": 2, "instruction": "Cook and serve hot."},
                ],
            }
        },
    )["createRecipe"]
    print("recipe:", name, "household:", rec["householdId"], "status:", rec["status"])
    return rec


def submit(rid):
    gql(
        MEMBER,
        "mutation($id: ID!) { submitRecipeForApproval(id: $id) { id status } }",
        {"id": rid},
        soft=True,
    )


stirfry = create_member_recipe(
    "Member's Weeknight Stir-Fry", "A quick household favorite, still private."
)
dumpling = create_member_recipe(
    "Grandma's Dumpling Soup", "Family recipe — shared for approval."
)
nachos = create_member_recipe(
    "Quick Microwave Nachos", "Dorm-room classic."
)

# Pending: submit the dumpling soup (idempotent-ish — resubmit errors are soft).
if dumpling.get("status") not in ("pending", "approved"):
    submit(dumpling["id"])
    print("submitted: dumpling soup")

# Rejected: submit then have the admin reject with a reason.
if nachos.get("status") not in ("rejected",):
    submit(nachos["id"])
    gql(
        ADMIN,
        "mutation($id: ID!, $reason: String!) { rejectRecipe(id: $id, reason: $reason) { id status } }",
        {"id": nachos["id"], "reason": "Needs precise measurements and timings."},
        soft=True,
    )
    print("rejected: nachos")

# Slot the private stir-fry into the household meal plan — proves private
# recipes drive planning.
plans = gql(MEMBER, "{ mealPlans(page:1,pageSize:10){ items { id name } } }")[
    "mealPlans"
]["items"]
if plans:
    plan_id = plans[0]["id"]
    existing = gql(
        MEMBER,
        "query($id: ID!) { mealPlan(id: $id) { slots { recipe { id } } } }",
        {"id": plan_id},
    )
    slotted = any(
        s.get("recipe") and s["recipe"]["id"] == stirfry["id"]
        for s in (existing.get("mealPlan") or {}).get("slots") or []
    )
    if not slotted:
        gql(
            MEMBER,
            "mutation($input: AddMealSlotInput!) { addMealSlot(input: $input) { id } }",
            {
                "input": {
                    "mealPlanId": plan_id,
                    "dayOfWeek": 2,
                    "mealType": "dinner",
                    "recipeId": stirfry["id"],
                    "servings": 2,
                }
            },
            soft=True,
        )
        print("slotted: stir-fry into plan", plans[0]["name"])
else:
    print("WARN: no meal plan found — run seed_demo.py first")

print("len257 seed done")
