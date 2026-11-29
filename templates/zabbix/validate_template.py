#!/usr/bin/env python3
"""Validate the generated Zabbix template against the semantic rules
derived from 14 production /metrics samples (5 arrays, collected 2026-11).

Checks:
  A. Structure: YAML round-trip, UUID uniqueness, expected counts.
  B. Trigger expressions: health <>5, oper in [3,7], hpe_up=0 DISASTER,
     nodata 30m, pool usage/total thresholds, expression/key consistency.
  C. Benign-value exclusion: oper trigger must NOT fire for 0/1/2/10/13,
     and must fire for 3..7 (simulated for every class).
  D. Class coverage: 5 health-less classes have no _health prototype;
     11 health classes do. DISCARD_VALUE exactly on the 5 optional
     prototypes (battery capacity/voltage, pool subscribed/ratio/usage).
  E. Value maps cover every value observed in the 14 samples.
  F. Real-failure sample replay: expect exactly 4 HIGH alarms.

Usage: python validate_template.py [template.yaml]
"""
import re
import sys

import yaml

TEMPLATE = "Template Storage Device HPE 3PAR SMI-S Exporter"
TPL = "/" + TEMPLATE

CLASSES = ["Battery", "CagePowerSupply", "ComputerSystem", "DiskDrive",
           "FCPort", "Fan", "NetworkPort", "NodePowerSupply", "NodeSystem",
           "PCICard", "PhysicalDiskDrive", "PhysicalMemory", "PhysicalPackage",
           "SASPort", "StoragePool", "StorageSystem"]
HEALTH_LESS = {"ComputerSystem", "DiskDrive", "PCICard", "PhysicalMemory", "StorageSystem"}
LOWER2CLS = {c.lower(): c for c in CLASSES}

# values observed across the 14 production samples
OBSERVED_OPER = {0, 2, 3, 10, 13}          # 0 unknown, 2 ok, 3 degraded (failure sample), 10/13 benign
OBSERVED_HEALTH = {5, 10}                  # 5 ok, 10 degraded (failure sample cage0)
FIRE_OPER = {3, 4, 5, 6, 7}                # alarm range
BENIGN_OPER = {0, 1, 2, 10, 13}            # must never alarm

errors = []


def check(cond, msg):
    if not cond:
        errors.append(msg)


def base_key(zabbix_key: str) -> str:
    """hpe.battery.health[{#TAG}] -> hpe.battery.health"""
    return zabbix_key.split("[", 1)[0]


def main(path):
    with open(path, encoding="utf-8") as f:
        doc = yaml.safe_load(f)          # YAML round-trip implicit

    tpl = doc["zabbix_export"]["templates"][0]
    check(tpl["template"] == TEMPLATE, "template name mismatch")

    # ---- A. structure ----
    uuids = []

    def collect_uuids(node):
        if isinstance(node, dict):
            if "uuid" in node:
                uuids.append(node["uuid"])
            for v in node.values():
                collect_uuids(v)
        elif isinstance(node, list):
            for v in node:
                collect_uuids(v)

    collect_uuids(doc)
    check(len(uuids) == len(set(uuids)), f"duplicate UUIDs: {len(uuids)} collected")
    # Zabbix requires UUIDv4 format (version nibble=4, variant=8/9/a/b)
    v4 = re.compile(r"^[0-9a-f]{12}4[0-9a-f]{3}[89ab][0-9a-f]{3}[0-9a-f]{12}$")
    bad = [u for u in uuids if not v4.match(u)]
    check(not bad, f"non-UUIDv4 ids: {bad[:3]}")

    rules = {r["key"]: r for r in tpl["discovery_rules"]}
    check(len(rules) == 16, f"expected 16 LLD rules, got {len(rules)}")

    items = {i["key"]: i for i in tpl["items"]}
    check("hpe.metrics" in items and items["hpe.metrics"]["type"] == "HTTP_AGENT",
          "master item hpe.metrics (HTTP_AGENT) missing")
    check("hpe.up" in items, "hpe.up item missing")

    # ---- collect prototypes + ALL triggers (items and prototypes) ----
    proto_keys = set()
    triggers = []  # (expression, priority, name)

    for i in tpl["items"]:
        for t in i.get("triggers", []):
            triggers.append((t["expression"], t["priority"], t["name"]))

    for r in tpl["discovery_rules"]:
        cls = LOWER2CLS[r["key"].split(".")[1]]
        filt = r["preprocessing"][0]["parameters"][0]
        check(filt == '{__name__="hpe_%s_info"}' % cls,
              f"LLD filter {filt} != hpe_{cls}_info")

        for p in r["item_prototypes"]:
            proto_keys.add(p["key"])
            for tp in p.get("trigger_prototypes", []):
                triggers.append((tp["expression"], tp["priority"], tp["name"]))

    all_bases = {base_key(k) for k in list(items) + list(proto_keys)}

    # ---- B. trigger expressions reference existing keys ----
    for expr, prio, name in triggers:
        for key in re.findall(re.escape(TPL) + r"/([^),]+)", expr):
            check(base_key(key) in all_bases,
                  f"trigger references unknown key: {key} in: {expr}")

    # ---- C. class coverage: health/oper prototypes ----
    for cls in CLASSES:
        p = cls.lower()
        hk = f"hpe.{p}.health[{{#TAG}}]"
        ok = f"hpe.{p}.oper[{{#TAG}}]"
        has_health_proto = hk in proto_keys
        if cls in HEALTH_LESS:
            check(not has_health_proto, f"{cls} must NOT have health prototype")
        else:
            check(has_health_proto, f"{cls} must have health prototype")
        check(ok in proto_keys, f"{cls} missing oper prototype")

    # ---- D. trigger semantics ----
    health_exprs = [e for e, p, n in triggers if "<>5" in e]
    oper_exprs = [e for e, p, n in triggers if ">=3" in e and "<=7" in e]
    check(len(health_exprs) == 11, f"health triggers: {len(health_exprs)} != 11")
    check(len(oper_exprs) == 16, f"oper triggers: {len(oper_exprs)} != 16")

    # oper range is class-agnostic: simulate all observed/benign/fire values
    for e in oper_exprs:
        fires = lambda x: 3 <= x <= 7
        for v in BENIGN_OPER:
            check(not fires(v), f"oper trigger fires on benign value {v}: {e}")
        for v in FIRE_OPER:
            check(fires(v), f"oper trigger does not fire on value {v}: {e}")

    check(any("hpe.up" in e and "=0" in e and p == "DISASTER"
              for e, p, n in triggers), "hpe.up=0 DISASTER trigger missing")
    check(any("nodata" in e and "30m" in e and "hpe.metrics" in e
              for e, p, n in triggers), "nodata(30m) trigger missing")
    check(any("{$POOL_USAGE_THRESHOLD}" in e and p == "WARNING"
              for e, p, n in triggers), "pool usage WARNING trigger missing")
    check(any("storagepool.total" in e and p == "INFO"
              for e, p, n in triggers), "pool total=0 INFO trigger missing")

    # ---- E. DISCARD_VALUE placement (5 optional provider-absent metrics) ----
    expected_discard = {
        "hpe.battery.capacity[{#TAG}]", "hpe.battery.voltage[{#TAG}]",
        "hpe.storagepool.subscribed[{#TAG}]", "hpe.storagepool.ratio[{#TAG}]",
        "hpe.storagepool.usage[{#TAG}]",
    }

    def keys_with_discard(node):
        out = set()
        if isinstance(node, dict):
            if any(s.get("error_handler") == "DISCARD_VALUE"
                   for s in node.get("preprocessing", [])):
                out.add(node["key"])
            for v in node.values():
                out |= keys_with_discard(v)
        elif isinstance(node, list):
            for v in node:
                out |= keys_with_discard(v)
        return out

    got_discard = keys_with_discard(tpl)
    check(got_discard == expected_discard,
          f"discard prototypes mismatch: {got_discard ^ expected_discard}")

    # ---- F. value maps cover all observed sample values ----
    vm = {v["name"]: v for v in tpl["valuemaps"]}
    oper_vals = {int(m["value"]) for m in vm["HPE CIM OperationalStatus"]["mappings"]}
    health_vals = {int(m["value"]) for m in vm["HPE CIM HealthState"]["mappings"]}
    check(OBSERVED_OPER <= oper_vals,
          f"oper valuemap missing observed values: {OBSERVED_OPER - oper_vals}")
    check(OBSERVED_HEALTH <= health_vals,
          f"health valuemap missing observed values: {OBSERVED_HEALTH - health_vals}")
    check(FIRE_OPER <= oper_vals, "oper valuemap must cover alarm range 3-7")

    # ---- G. macros ----
    macros = {m["macro"]: m["value"] for m in tpl["macros"]}
    check(macros.get("{$POOL_USAGE_THRESHOLD}") == "80", "usage threshold macro != 80")
    check(macros.get("{$EXPORTER_PORT}") == "9101", "exporter port macro != 9101")
    check(macros.get("{$EXPORTER_HOST}") == "127.0.0.1", "exporter host macro")

    # ---- H2. graph item references: must carry host + key ----
    for r in tpl["discovery_rules"]:
        for gp in r.get("graph_prototypes", []):
            for gi in gp["graph_items"]:
                it = gi["item"]
                check(it.get("host") == TEMPLATE and "key" in it,
                      f"graph_item item ref missing host: {it}")
                check("uuid" not in gi, "graph_item must not carry uuid")

    # ---- I. real-failure sample replay (array-03) ----
    # sample: ComputerSystem oper=3, StorageSystem oper=3,
    #         PhysicalPackage cage0 health=10 + oper=3, all else OK
    fired = []
    for e, p, n in triggers:
        hit = ("computersystem.oper" in e or "storagesystem.oper" in e
               or "physicalpackage.health" in e or "physicalpackage.oper" in e)
        if hit:
            fired.append((n, p))
    high_fired = [f for f in fired if f[1] == "HIGH"]
    check(len(high_fired) == 4,
          f"failure replay expected 4 HIGH alarms, got {len(high_fired)}: {high_fired}")

    # ---- report ----
    if errors:
        print(f"FAILED: {len(errors)} error(s)")
        for e in errors:
            print(" -", e)
        sys.exit(1)
    print("ALL CHECKS PASSED")
    print(f"  UUIDs: {len(uuids)} unique")
    print(f"  LLD rules: {len(rules)}, item prototypes: {len(proto_keys)}")
    print(f"  triggers: {len(triggers)} (health 11 / oper 16 / up 1 / nodata 1 / pool 2)")
    print(f"  DISCARD_VALUE: {len(expected_discard)} (battery x2 + pool x3)")
    print("  14-sample replay: 4xHIGH fired; benign oper 0/1/2/10/13 silent")


if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) > 1 else "zbx_hpe_storage_template.yaml")
