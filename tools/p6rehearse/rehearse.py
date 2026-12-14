#!/usr/bin/env python3
"""P6 catalog-enrichment production rehearsal driver.

Runs the full production pipeline against an isolated postgres that matches
the production resource envelope (512 MiB / 0.5 CPU), measuring everything
the megaplan requires:

  - database/index growth per phase
  - backup artifact growth
  - memory/CPU during import (docker stats sampling)
  - search/UPC/OCR latency before vs after (catalogbench, read-only)
  - API behavior under catalog load (GraphQL latency through the real api)

The driver is checkpointed: each completed step is recorded in state.json
so a multi-hour run can resume after interruption. It never touches any
database except the isolated rehearsal instance on 127.0.0.1:5544.

Usage:
  python tools/p6rehearse/rehearse.py [--start-from STEP]

Steps: baseline, import_foundation, import_srlegacy, import_branded,
       activate, map, link, post_measure, api_measure, report
"""

import json
import os
import re
import subprocess
import sys
import threading
import time
import urllib.request
from datetime import datetime, timezone

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
OUT = os.path.join(ROOT, "docs", "p6rehearsal")
STATE = os.path.join(OUT, "state.json")
COMPOSE = ["docker", "compose", "-p", "lena2p6", "--env-file", ".env.p6rehearsal",
           "-f", "docker-compose.p6rehearsal.yml"]
DSN_SUPER = "postgres://lena:p6rehearsal-pw-not-for-production@127.0.0.1:5544/lena?sslmode=disable"
DSN_APP = "postgres://lena_app:p6rehearsal-app-pw-not-for-production@127.0.0.1:5544/lena?sslmode=disable"
# Inside the docker network the ops containers reach the db as `db`.
DSN_APP_NET = "postgres://lena_app:p6rehearsal-app-pw-not-for-production@db:5432/lena?sslmode=disable"
ARCHIVES = {
    "foundation": "/archives/FoodData_Central_foundation_food_json_2026-10-29.zip",
    "srlegacy": "/archives/FoodData_Central_sr_legacy_food_json_2018-04.zip",
    "branded": "/archives/FoodData_Central_branded_food_json_2026-10-29.zip",
}
ARCHIVE_HOST_DIR = os.environ.get("P6_ARCHIVE_DIR", r"C:\wip\MealPlan")
API_IMAGE = "lena2-api:p6rehearsal"

STEPS = ["baseline", "import_foundation", "import_srlegacy", "import_branded",
         "activate", "map", "link", "post_measure", "api_measure", "report"]


def log(msg):
    print(f"[{datetime.now().strftime('%H:%M:%S')}] {msg}", flush=True)


def run(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def psql(sql, superuser=True):
    """Run sql inside the db container; returns stdout."""
    r = run(["docker", "exec", "lena2p6-db-1", "psql", "-U", "lena", "-d", "lena", "-tAc", sql])
    if r.returncode != 0:
        raise RuntimeError(f"psql failed: {r.stderr.strip()[:300]}")
    return r.stdout.strip()


def load_state():
    if os.path.exists(STATE):
        return json.load(open(STATE))
    return {"done": [], "measurements": {}, "started_at": None}


def save_state(st):
    os.makedirs(OUT, exist_ok=True)
    json.dump(st, open(STATE, "w"), indent=2)


def db_size_report():
    rows = psql(r"""
      SELECT json_agg(row_to_json(t)) FROM (
        SELECT relname,
               pg_total_relation_size(c.oid) AS total_bytes,
               pg_relation_size(c.oid) AS table_bytes,
               pg_indexes_size(c.oid) AS index_bytes
        FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = 'inventory' AND c.relkind = 'r'
        ORDER BY pg_total_relation_size(c.oid) DESC LIMIT 15
      ) t""")
    total = psql("SELECT pg_database_size('lena')")
    counts = psql(r"""
      SELECT json_build_object(
        'items', (SELECT count(*) FROM inventory.item),
        'item_source', (SELECT count(*) FROM inventory.item_source),
        'source_nutrient', (SELECT count(*) FROM inventory.source_nutrient),
        'ingredients', (SELECT count(*) FROM inventory.ingredient),
        'ingredient_source', (SELECT count(*) FROM inventory.ingredient_source),
        'linked', (SELECT count(*) FROM inventory.item WHERE ingredient_id IS NOT NULL),
        'deprecated', (SELECT count(*) FROM inventory.item WHERE deprecated_at IS NOT NULL)
      )""")
    return {
        "db_total_bytes": int(total),
        "top_tables": json.loads(rows or "[]"),
        "counts": json.loads(counts or "{}"),
    }


def backup_size():
    """Custom-format pg_dump size — the production backup artifact payload
    (age encryption is length-preserving within a few hundred bytes)."""
    r = run(["docker", "exec", "lena2p6-db-1", "sh", "-c",
             "pg_dump -U lena -d lena -Fc | wc -c"])
    if r.returncode != 0:
        raise RuntimeError(f"pg_dump failed: {r.stderr[:200]}")
    return int(r.stdout.strip())


class StatsSampler(threading.Thread):
    """Samples docker stats for the db + ops containers during a step."""

    def __init__(self):
        super().__init__(daemon=True)
        self.samples = []
        self._stop = threading.Event()

    def run(self):
        while not self._stop.is_set():
            r = run(["docker", "stats", "--no-stream", "--format",
                     "{{.Name}}|{{.CPUPerc}}|{{.MemUsage}}", "lena2p6-db-1"])
            for line in r.stdout.splitlines():
                parts = line.split("|")
                if len(parts) == 3:
                    mem = parts[2].split("/")[0].strip()
                    self.samples.append({
                        "t": time.time(), "container": parts[0],
                        "cpu": parts[1], "mem": mem,
                    })
            self._stop.wait(5)

    def finish(self):
        self._stop.set()
        self.join(timeout=5)
        mems = []
        for s in self.samples:
            m = re.match(r"([\d.]+)\s*([MGK]i?B)", s["mem"])
            if m:
                v = float(m.group(1))
                if m.group(2).lower().startswith("g"):
                    v *= 1024
                elif m.group(2).lower().startswith("k"):
                    v /= 1024
                mems.append(v)
        return {
            "samples": len(self.samples),
            "db_mem_peak_mib": max(mems) if mems else None,
            "db_mem_final_mib": mems[-1] if mems else None,
        }


def run_ops(subcmd_args, step_name, report_name):
    """Run one pipeline step as a one-shot capped container on the rehearsal
    network, exactly the shape the production runbook prescribes."""
    os.makedirs(os.path.join(OUT, "reports"), exist_ok=True)
    container_report = f"/reports/{report_name}"
    cmd = [
        "docker", "run", "--rm",
        "--network", "lena2p6_default",
        "--memory", "384m", "--cpus", "0.75",
        "-v", f"{ARCHIVE_HOST_DIR}:/archives:ro",
        "-v", f"{os.path.join(OUT, 'reports')}:/reports",
        API_IMAGE, "ops",
    ] + subcmd_args + ["-dsn", DSN_APP_NET, "-operator", "p6rehearsal",
                       "-report", container_report]
    sampler = StatsSampler()
    sampler.start()
    started = time.time()
    log(f"{step_name}: launching ops container")
    logfile = os.path.join(OUT, "reports", f"{step_name}.log")
    with open(logfile, "w") as lf:
        proc = subprocess.Popen(cmd, cwd=ROOT, stdout=lf, stderr=subprocess.STDOUT, text=True)
        rc = proc.wait()
    dur = time.time() - started
    stats = sampler.finish()
    with open(logfile) as lf:
        tail = lf.read()[-500:]
    if rc != 0:
        raise RuntimeError(f"{step_name} failed rc={rc}: {tail}")
    report_path = os.path.join(OUT, "reports", report_name)
    report = json.load(open(report_path)) if os.path.exists(report_path) else {}
    return {"duration_s": round(dur, 1), "stats": stats, "report": report}


def catalogbench(tag):
    """Read-only latency/quality measurement against the rehearsal db."""
    log(f"catalogbench[{tag}]: measuring")
    os.makedirs(os.path.join(OUT, "reports"), exist_ok=True)
    out = os.path.join(OUT, "reports", f"catalogbench-{tag}.json")
    # catalogbench must run where Go can — the freeze makes host execution
    # unreliable, so run it inside a golang container with the source mounted.
    dsn_net = DSN_APP_NET
    cmd = [
        "docker", "run", "--rm",
        "--network", "lena2p6_default",
        "-v", f"{ROOT}:/src", "-w", "/src",
        "-e", "GOCACHE=/tmp/gocache", "-e", "GOMODCACHE=/tmp/gomodcache",
        "-v", "lena2p6-gomodcache:/tmp/gomodcache",
        "golang:1.26-alpine",
        "go", "run", "./tools/catalogbench",
        "-dsn", dsn_net,
        "-bench", "tools/catalogbench/benchmark.json",
        "-out", f"/src/docs/p6rehearsal/reports/catalogbench-{tag}.json",
    ]
    r = subprocess.run(cmd, capture_output=True, text=True, cwd=ROOT)
    open(os.path.join(OUT, "reports", f"catalogbench-{tag}.log"), "w").write(r.stdout + "\n--ERR--\n" + r.stderr)
    if r.returncode != 0 or not os.path.exists(out):
        raise RuntimeError(f"catalogbench[{tag}] failed: {r.stderr[-400:]}")
    return json.load(open(out))


def step_baseline(st):
    m = st["measurements"]
    log("baseline: collecting")
    m["baseline"] = {
        "db": db_size_report(),
        "backup_bytes": backup_size(),
        "bench": catalogbench("baseline"),
        "at": datetime.now(timezone.utc).isoformat(),
    }
    log(f"baseline: db={m['baseline']['db']['db_total_bytes']/1e6:.0f}MB backup={m['baseline']['backup_bytes']/1e6:.0f}MB")


def step_import(which):
    def fn(st):
        res = run_ops(["import", "-archive", ARCHIVES[which], "-type", which],
                      f"import_{which}", f"import-{which}.json")
        st["measurements"][f"import_{which}"] = {**res, "db_after": db_size_report(),
                                                "at": datetime.now(timezone.utc).isoformat()}
    return fn


def step_activate(st):
    batches = psql("SELECT string_agg(batch_id::text, ',') FROM inventory.import_batch")
    log(f"activate: batches {batches}")
    res = run_ops(["activate", "-op", "all", "-batch", batches],
                  "activate", "activate.json")
    st["measurements"]["activate"] = {**res, "db_after": db_size_report(),
                                      "at": datetime.now(timezone.utc).isoformat()}


def step_map(st):
    res = run_ops(["map"], "map", "map.json")
    st["measurements"]["map"] = {**res, "db_after": db_size_report(),
                                 "at": datetime.now(timezone.utc).isoformat()}


def step_link(st):
    res = run_ops(["link"], "link", "link.json")
    st["measurements"]["link"] = {**res, "db_after": db_size_report(),
                                  "at": datetime.now(timezone.utc).isoformat()}


def step_post_measure(st):
    log("post_measure: collecting")
    st["measurements"]["post"] = {
        "db": db_size_report(),
        "backup_bytes": backup_size(),
        "bench": catalogbench("post"),
        "at": datetime.now(timezone.utc).isoformat(),
    }


def mint_access_token(user_id, secret):
    """HS256 session token identical to what internal/session signs —
    the rehearsal api runs with a known secret so probes can authenticate."""
    import base64
    import hashlib
    import hmac as hmac_mod

    def b64(data):
        return base64.urlsafe_b64encode(data).rstrip(b"=").decode()

    now = int(time.time())
    header = b64(json.dumps({"alg": "HS256", "typ": "JWT"}).encode())
    payload = b64(json.dumps({"iss": "lena", "sub": str(user_id),
                              "iat": now, "exp": now + 900}).encode())
    sig = hmac_mod.new(secret.encode(), f"{header}.{payload}".encode(), hashlib.sha256).digest()
    return f"{header}.{payload}.{b64(sig)}"


def ensure_api_user():
    """Idempotently insert an approved, active rehearsal user+household so
    authenticated GraphQL probes measure the real user path."""
    psql("""
      INSERT INTO household.households (created_by)
      SELECT 'p6rehearsal' WHERE NOT EXISTS (
        SELECT 1 FROM household.households h JOIN identity.users u ON u.household_id = h.household_id
        WHERE u.email = 'p6rehearsal@example.com')""")
    psql("""
      INSERT INTO identity.users (provider, external_subject, email, display_name, is_active,
        created_by, role, household_id, approval_status, disclaimer_accepted_at, household_role)
      SELECT 'google', 'p6rehearsal-sub', 'p6rehearsal@example.com', 'P6 Rehearsal', true,
        'p6rehearsal', 'admin', h.household_id, 'approved', now(), 'owner'
      FROM household.households h
      WHERE NOT EXISTS (SELECT 1 FROM identity.users WHERE email = 'p6rehearsal@example.com')
      ORDER BY h.household_id LIMIT 1""")
    row = psql("SELECT user_id, household_id IS NOT NULL FROM identity.users WHERE email = 'p6rehearsal@example.com'")
    uid = int(row.split("|")[0])
    # household assignment survives separate runs too
    psql(f"""
      UPDATE identity.users SET household_id = COALESCE(household_id,
        (SELECT min(household_id) FROM household.households))
      WHERE user_id = {uid}""")
    return uid


def gql(query, variables=None, token=None):
    body = json.dumps({"query": query, "variables": variables or {}}).encode()
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    req = urllib.request.Request("http://127.0.0.1:8088/graphql", data=body, headers=headers)
    t0 = time.time()
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            payload = resp.read()
    except urllib.error.HTTPError as e:
        payload = e.read()
        if time.time() - t0 < 0.001:
            raise
    data = json.loads(payload or b"{}")
    return (time.time() - t0) * 1000, data


def step_api_measure(st):
    log("api_measure: starting api service")
    r = run(COMPOSE + ["--profile", "api", "up", "-d", "api"], cwd=ROOT)
    if r.returncode != 0:
        raise RuntimeError(f"api up failed: {r.stderr[-300:]}")
    # wait for readiness
    for _ in range(60):
        try:
            with urllib.request.urlopen("http://127.0.0.1:8088/health", timeout=2):
                break
        except Exception:
            time.sleep(2)
    uid = ensure_api_user()
    token = mint_access_token(uid, "p6rehearsal-session-secret")
    probes = {}
    errors = {}
    searches = ["milk", "jasmine rice", "organic peanut butter", "zzznothing"]
    for q in searches:
        samples = []
        for _ in range(5):
            ms, data = gql("query($s:String){ items(search:$s, page:1, pageSize:20){ items { name } pageInfo { totalCount } } }", {"s": q}, token)
            samples.append(round(ms, 1))
            if data.get("errors"):
                errors[q] = str(data["errors"])[:200]
        probes[f"search:{q}"] = sorted(samples)
    st["measurements"]["api"] = {
        "probes_ms_sorted": probes,
        "errors": errors or None,
        "note": "authenticated GraphQL latency through the production-shaped api (384MiB/0.75CPU caps); sorted 5-sample series per probe, median is index 2",
        "at": datetime.now(timezone.utc).isoformat(),
    }
    log(f"api_measure: {json.dumps({k: v[2] for k, v in probes.items()})}")


def step_report(st):
    m = st["measurements"]
    out = {
        "generated_at": datetime.now(timezone.utc).isoformat(),
        "measurements": m,
    }
    json.dump(out, open(os.path.join(OUT, "report.json"), "w"), indent=2)
    log("report: docs/p6rehearsal/report.json written")


STEP_FNS = {
    "baseline": step_baseline,
    "import_foundation": step_import("foundation"),
    "import_srlegacy": step_import("srlegacy"),
    "import_branded": step_import("branded"),
    "activate": step_activate,
    "map": step_map,
    "link": step_link,
    "post_measure": step_post_measure,
    "api_measure": step_api_measure,
    "report": step_report,
}


def ensure_stack():
    log("ensuring rehearsal stack (db + migrations + seed)")
    r = run(COMPOSE + ["up", "-d", "db"], cwd=ROOT)
    if r.returncode != 0:
        raise RuntimeError(f"db up failed: {r.stderr[-300:]}")
    for _ in range(60):
        h = run(["docker", "inspect", "--format", "{{.State.Health.Status}}", "lena2p6-db-1"])
        if h.stdout.strip() == "healthy":
            break
        time.sleep(2)
    r = run(COMPOSE + ["up", "db-migrate", "db-grant", "db-seed"], cwd=ROOT)
    if r.returncode != 0:
        raise RuntimeError(f"seed chain failed: {r.stderr[-300:]}")
    log("seed chain complete")


def main():
    start_from = STEPS[0]
    if "--start-from" in sys.argv:
        start_from = sys.argv[sys.argv.index("--start-from") + 1]
    skip_seed = "--no-seed" in sys.argv
    st = load_state()
    if st["started_at"] is None:
        st["started_at"] = datetime.now(timezone.utc).isoformat()
    idx = STEPS.index(start_from)
    if idx == 0 and not skip_seed:
        ensure_stack()
    elif not skip_seed:
        log("resuming — assuming stack is up (use --no-seed to silence this)")
    for step in STEPS[idx:]:
        if step in st["done"]:
            log(f"{step}: already done, skipping")
            continue
        log(f"=== {step} ===")
        STEP_FNS[step](st)
        st["done"].append(step)
        save_state(st)
        log(f"=== {step} complete ===")
    log("rehearsal complete")


if __name__ == "__main__":
    main()
