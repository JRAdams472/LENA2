#!/usr/bin/env python3
"""Seed the LEN-233 proof fixtures into the lena2shots stack:
  - brand + product "LEN233 Matzo Meal Product" with a nutrient panel
    (the popup's pickable search hit)
  - one synthetic USDA Foundation row whose canonical key is 'quinoa'
    (the direct-hit branch: creating 'len233 quinoa' attaches nutrition
    at creation time, so no popup opens)
Idempotent by virtue of running once per fresh shots db; re-running adds
duplicate rows, which does not affect the proof branches.
"""
import json
import os
import subprocess
import urllib.request

API = os.environ.get("DEMO_API", "http://localhost/graphql")
ISSUER = os.environ.get("DEMO_ISSUER", "http://localhost:8085")


def token(sub, email, name):
    url = f"{ISSUER}/token?sub={sub}&email={email}&name={urllib.parse.quote(name)}"
    return json.load(urllib.request.urlopen(url))["id_token"]


def gql(tok, query, variables=None):
    req = urllib.request.Request(
        API,
        data=json.dumps({"query": query, "variables": variables or {}}).encode(),
        headers={
            "Content-Type": "application/json",
            "Authorization": f"Bearer {tok}",
        },
    )
    res = json.load(urllib.request.urlopen(req))
    if res.get("errors"):
        raise RuntimeError(f"GraphQL error: {res['errors']} in {query[:80]}")
    return res["data"]


ADMIN = token("e2e-user-1", "e2e@example.com", "E2E User")

# 1. Brand + product with a nutrient panel.
brand = gql(ADMIN, 'mutation($name: String!) { createBrand(input: {name: $name}) { id } }', {"name": "LEN233 Manischewitz"})["createBrand"]
categories = gql(ADMIN, "{ categories { id name } }")["categories"]
units = gql(ADMIN, "{ units { id name abbreviation } }")["units"]
gram = next(u for u in units if u["name"] == "gram" or u["abbreviation"] == "g")

existing = gql(ADMIN, 'query($s: String) { items(page: 1, pageSize: 5, search: $s) { items { id name } } }', {"s": "LEN233 Matzo Meal"})["items"]["items"]
if existing:
    item_id = existing[0]["id"]
    print("product already exists:", item_id)
else:
    item = gql(
        ADMIN,
        "mutation($input: CreateItemInput!) { createItem(input: $input) { id } }",
        {"input": {
            "name": "LEN233 Matzo Meal Product",
            "brandId": brand["id"],
            "upc12": "070292700112",
            "categoryId": categories[0]["id"],
            "unit": gram["abbreviation"] or gram["name"],
            "netWeight": 454,
            "isMetric": True,
        }},
    )["createItem"]
    item_id = item["id"]
    print("product created:", item_id)

nutrient_ids = {n["name"]: n["id"] for n in gql(ADMIN, "{ nutrientTypes { id name unit } }")["nutrientTypes"]}
entries = [
    {"nutrientId": nutrient_ids["Calories"], "amount": 395},
    {"nutrientId": nutrient_ids["Protein"], "amount": 9.8},
    {"nutrientId": nutrient_ids["Carbohydrates"], "amount": 82},
]
gql(
    ADMIN,
    "mutation($id: ID!, $entries: [ItemNutrientEntryInput!]!) { setItemNutrients(itemId: $id, entries: $entries) { id } }",
    {"id": item_id, "entries": entries},
)
print("product nutrients seeded")

# 2. Synthetic USDA rows for the direct-hit branch. 'Len233 quinoa, raw'
# canonicalizes to key 'quinoa' — identical to the plain name's key.
sql = """
INSERT INTO inventory.import_batch (source_type, archive_filename, archive_sha256, archive_bytes, operator, status)
VALUES ('foundation', 'len233-proof.zip', 'len233proof', 1, 'len233-proof', 'completed')
ON CONFLICT DO NOTHING;
WITH b AS (SELECT batch_id FROM inventory.import_batch WHERE archive_sha256 = 'len233proof' LIMIT 1)
INSERT INTO inventory.ingredient_source (batch_id, row_index, fdc_id, data_type, description_raw, review_state)
SELECT batch_id, 1, 990001, 'Foundation', 'Len233 quinoa, raw', 'no_match' FROM b
ON CONFLICT DO NOTHING;
INSERT INTO inventory.source_nutrient (batch_id, fdc_id, nutrient_fdc_id, nutrient_number, nutrient_name, nutrient_unit, amount)
SELECT batch_id, 990001, 1008, '208', 'Energy', 'kcal', 368 FROM inventory.import_batch WHERE archive_sha256 = 'len233proof'
ON CONFLICT DO NOTHING;
"""
out = subprocess.run(
    ["docker", "exec", "lena2shots-db-1", "psql", "-U", "lena", "-d", "lena", "-v", "ON_ERROR_STOP=1", "-c", sql],
    capture_output=True, text=True,
)
if out.returncode != 0:
    raise RuntimeError(f"psql failed: {out.stderr}")
print("usda rows seeded")
print("len233 fixtures ready")
