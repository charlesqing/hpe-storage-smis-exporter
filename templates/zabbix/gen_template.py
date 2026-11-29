#!/usr/bin/env python3
"""Generate a Zabbix 7.0 template for hpe-storage-smis-exporter.

Mirrors the Dell PowerStore exporter template pattern:
  HTTP_AGENT master item (/metrics, TEXT) -> PROMETHEUS_TO_JSON LLD per
  component class -> DEPENDENT item prototypes via PROMETHEUS_PATTERN ->
  trigger prototypes.

Usage: python gen_template.py > zbx_hpe_storage_template.yaml
"""
import uuid

TEMPLATE = "Template Storage Device HPE 3PAR SMI-S Exporter"
TPL = f"/{TEMPLATE}"  # trigger expression prefix

# component classes exported by hpe-storage-smis-exporter (discoveryClasses prefixes)
# has_health=False for classes whose provider never populates HealthState
# (verified against production /metrics output 2026-11)
CLASSES = [
    # (Prefix,                Chinese name,      has_health, alert_prio)
    ("Battery",               "电池",             True,  "HIGH"),
    ("CagePowerSupply",       "笼位电源",         True,  "HIGH"),
    ("ComputerSystem",        "存储阵列",         False, "HIGH"),
    ("DiskDrive",             "内部磁盘(SSD/缓存)", False, "AVERAGE"),
    ("FCPort",                "FC 端口",          True,  "AVERAGE"),
    ("Fan",                   "风扇",             True,  "AVERAGE"),
    ("NetworkPort",           "以太网端口",       True,  "AVERAGE"),
    ("NodePowerSupply",       "节点电源",         True,  "HIGH"),
    ("NodeSystem",            "控制器节点",       True,  "HIGH"),
    ("PCICard",               "PCI 卡",           False, "AVERAGE"),
    ("PhysicalDiskDrive",     "物理硬盘",         True,  "HIGH"),
    ("PhysicalMemory",        "内存",             False, "AVERAGE"),
    ("PhysicalPackage",       "硬盘笼/机箱",      True,  "HIGH"),
    ("SASPort",               "SAS 端口",         True,  "AVERAGE"),
    ("StoragePool",           "存储池/CPG",       True,  "HIGH"),
    ("StorageSystem",         "存储系统",         False, "HIGH"),
]

HEALTH_MAP = [("0", "Unknown 未知"), ("5", "OK 正常"), ("10", "Degraded/Warning 降级"),
              ("15", "Minor Failure 轻微故障"), ("20", "Major Failure 严重故障"),
              ("25", "Critical Failure 关键故障"), ("30", "Non-Recoverable 不可恢复")]
OPER_MAP = [("0", "Unknown 未知"), ("1", "Other 其他"), ("2", "OK 正常"),
            ("3", "Degraded 降级"), ("4", "Stressed 受压"), ("5", "Predictive Failure 预测故障"),
            ("6", "Error 错误"), ("7", "Non-Recoverable Error 不可恢复"),
            ("10", "Stopped 停止(良性)"), ("13", "OK, Power Save 正常省电(良性)")]


def uid(key: str) -> str:
    """Deterministic UUID in UUIDv4 format.

    Zabbix import requires UUIDv4 (version nibble = 4, variant nibble in
    8/9/a/b). Base is uuid5 for determinism, then patched to v4 format.
    """
    h = uuid.uuid5(uuid.NAMESPACE_URL, f"hpe-smis-zbx:{key}").hex
    return h[:12] + "4" + h[13:16] + "8" + h[17:]


def pattern(sel: str, mode: str, label: str = "", discard: bool = False) -> list:
    p = {"value": ["value", ""], "label": ["label", label]}[mode]
    step = {"type": "PROMETHEUS_PATTERN", "parameters": [sel, p[0], p[1]]}
    # Optional metrics absent from many providers (battery capacity/voltage,
    # pool subscribed/ratio/usage on total=0 pools): discard instead of
    # leaving discovered items unsupported.
    if discard:
        step["error_handler"] = "DISCARD_VALUE"
    return [step]


def trig(key: str, expr: str, name: str, prio: str, desc: str = "") -> dict:
    t = {"uuid": uid(f"trigger:{key}:{expr}"), "expression": expr, "name": name,
         "priority": prio, "manual_close": "YES"}
    if desc:
        t["description"] = desc
    return t


def build():
    # ---- master item (single /metrics endpoint) ----
    master = {
        "uuid": uid("item:master"),
        "name": "HPE SMI-S Metrics Raw",
        "type": "HTTP_AGENT",
        "key": "hpe.metrics",
        "delay": "5m",
        "history": "1d",
        "trends": "0",
        "value_type": "TEXT",
        "timeout": "60s",
        "url": "http://{$EXPORTER_HOST}:{$EXPORTER_PORT}/metrics",
        "description": ("全量抓取 exporter 的 /metrics 输出。一个 Zabbix host 对应一个 exporter "
                        "进程（即一台阵列）。采集不到数据时由 nodata 触发器告警。"),
        "triggers": [trig("hpe.metrics",
                          f"nodata({TPL}/hpe.metrics,30m)=1",
                          "exporter 指标采集不到数据，请检查 exporter 进程与网络！",
                          "HIGH", "30 分钟内 /metrics 无任何数据。")],
    }

    # ---- hpe_up connection item ----
    up = {
        "uuid": uid("item:up"),
        "name": "Exporter 与存储阵列连接状态",
        "type": "DEPENDENT",
        "key": "hpe.up",
        "delay": "0",
        "trends": "0",
        "value_type": "FLOAT",
        "valuemap": {"name": "HPE Connection State"},
        "preprocessing": pattern("hpe_up", "value"),
        "master_item": {"key": "hpe.metrics"},
        "description": "hpe_up: 1=连接正常, 0=断连。单 exporter 进程只服务一台阵列。",
        "triggers": [trig("hpe.up", f"last({TPL}/hpe.up)=0",
                          "与存储阵列的连接中断", "DISASTER",
                          "exporter 与阵列 SMI-S 的连接断开（hpe_up=0）。")],
    }

    # ---- per-class LLD ----
    discovery_rules = []
    for prefix, cname, has_health, prio in CLASSES:
        p = prefix.lower()
        protos = []
        trig_protos = []

        health_key = f"hpe.{p}.health[{{#TAG}}]"
        oper_key = f"hpe.{p}.oper[{{#TAG}}]"

        if has_health:
            protos.append({
                "uuid": uid(f"proto:{prefix}:health"),
                "name": f"[{{#TAG}}] {cname}: 健康状态",
                "type": "DEPENDENT",
                "key": health_key,
                "delay": "0",
                "value_type": "FLOAT",
                "valuemap": {"name": "HPE CIM HealthState"},
                "preprocessing": pattern(f"hpe_{prefix}_health{{tag=\"{{#TAG}}\"}}", "value"),
                "master_item": {"key": "hpe.metrics"},
                "tags": [{"tag": "Application", "value": p.lower()}],
                "trigger_prototypes": [trig(health_key,
                                            f"last({TPL}/{health_key})<>5",
                                            f"[{{#TAG}}] {cname}: 健康状态异常 ({{ITEM.LASTVALUE1}})",
                                            prio,
                                            "CIM HealthState != 5 (OK)。值含义见值映射表。")],
            })

        oper_expr = f"last({TPL}/{oper_key})>=3 and last({TPL}/{oper_key})<=7"
        protos.append({
            "uuid": uid(f"proto:{prefix}:oper"),
            "name": f"[{{#TAG}}] {cname}: 运行状态",
            "type": "DEPENDENT",
            "key": oper_key,
            "delay": "0",
            "value_type": "FLOAT",
            "valuemap": {"name": "HPE CIM OperationalStatus"},
            "preprocessing": pattern(f"hpe_{prefix}_oper{{tag=\"{{#TAG}}\"}}", "value"),
            "master_item": {"key": "hpe.metrics"},
            "tags": [{"tag": "Application", "value": p.lower()}],
            "trigger_prototypes": [trig(oper_key, oper_expr,
                                        f"[{{#TAG}}] {cname}: 运行状态故障 ({{ITEM.LASTVALUE1}})",
                                        "HIGH" if prefix in ("ComputerSystem", "StorageSystem") else prio,
                                        "CIM OperationalStatus 3-7 为故障值；10(Stopped)/13(Power Save) 为良性，不告警。")],
        })

        # info labels as inventory-ish TEXT items
        for field, label in (("element_name", "显示名称"), ("serial", "序列号")):
            ikey = f"hpe.{p}.{field}[{{#TAG}}]"
            protos.append({
                "uuid": uid(f"proto:{prefix}:{field}"),
                "name": f"[{{#TAG}}] {cname}: {label}",
                "type": "DEPENDENT",
                "key": ikey,
                "delay": "0",
                "trends": "0",
                "value_type": "TEXT",
                "preprocessing": pattern(f"hpe_{prefix}_info{{tag=\"{{#TAG}}\"}}", "label", field),
                "master_item": {"key": "hpe.metrics"},
                "tags": [{"tag": "Application", "value": p.lower()}],
            })

        # class-specific extra metrics
        if prefix == "Battery":
            for metric, key, name, units in (("hpe_Battery_capacity", "capacity", "剩余容量", ""),
                                             ("hpe_Battery_voltage", "voltage", "电压", "V")):
                bkey = f"hpe.battery.{key}[{{#TAG}}]"
                protos.append({
                    "uuid": uid(f"proto:Battery:{key}"),
                    "name": f"[{{#TAG}}] 电池: {name}",
                    "type": "DEPENDENT",
                    "key": bkey,
                    "delay": "0",
                    "value_type": "FLOAT",
                    "units": units,
                    "preprocessing": pattern(f"{metric}{{tag=\"{{#TAG}}\"}}", "value", discard=True),
                    "master_item": {"key": "hpe.metrics"},
                    "tags": [{"tag": "Application", "value": "battery"}],
                })

        if prefix == "StoragePool":
            for metric, key, name, units in (
                    ("hpe_StoragePool_total_capacity_bytes", "total", "总容量", "B"),
                    ("hpe_StoragePool_free_capacity_bytes", "free", "剩余容量", "B"),
                    ("hpe_StoragePool_subscribed_capacity_bytes", "subscribed", "已分配容量", "B"),
                    ("hpe_StoragePool_usage_percent", "usage", "使用率", "%"),
                    ("hpe_StoragePool_overprv_ratio", "ratio", "超配比", ":1")):
                ckey = f"hpe.storagepool.{key}[{{#TAG}}]"
                proto = {
                    "uuid": uid(f"proto:StoragePool:{key}"),
                    "name": f"[{{#TAG}}] 存储池: {name}",
                    "type": "DEPENDENT",
                    "key": ckey,
                    "delay": "0",
                    "value_type": "FLOAT",
                    "units": units,
                    # subscribed/ratio/usage are absent from most providers
                    # (usage missing whenever total=0): discard to avoid
                    # unsupported items. total/free keep strict mode so a
                    # missing capacity metric stays visible.
                    "preprocessing": pattern(f"{metric}{{tag=\"{{#TAG}}\"}}", "value",
                                             discard=key in ("subscribed", "ratio", "usage")),
                    "master_item": {"key": "hpe.metrics"},
                    "tags": [{"tag": "Application", "value": "storagepool"}],
                }
                if key == "usage":
                    usage_expr = "last(" + TPL + "/" + ckey + ")>{$POOL_USAGE_THRESHOLD}"
                    proto["trigger_prototypes"] = [trig(ckey,
                                                        usage_expr,
                                                        "[{#TAG}] 存储池使用率超过 {$POOL_USAGE_THRESHOLD}%",
                                                        "WARNING",
                                                        "部分池 total=0 时该指标缺失，属 provider 数据异常。")]
                if key == "total":
                    proto["trigger_prototypes"] = [trig(ckey,
                                                        f"last({TPL}/{ckey})=0",
                                                        "[{#TAG}] 存储池总容量为 0，provider 数据异常",
                                                        "INFO",
                                                        "TotalManagedSpace=0 时容量/使用率不可用，需检查 SMI-S Provider。")]
                protos.append(proto)

            # graph prototype: capacity trend
            discovery_graph = {
                "uuid": uid("graph:StoragePool"),
                "name": "[{#TAG}] 存储池容量趋势",
                "graph_items": [
                    {"item": {"host": TEMPLATE, "key": f"hpe.storagepool.total[{{#TAG}}]"},
                     "drawtype": "GRADIENT_LINE", "color": "1A7C11", "sortorder": "0"},
                    {"item": {"host": TEMPLATE, "key": f"hpe.storagepool.free[{{#TAG}}]"},
                     "drawtype": "GRADIENT_LINE", "color": "2774A4", "sortorder": "1"},
                ],
            }

        rule = {
            "uuid": uid(f"lld:{prefix}"),
            "name": f"{cname} 发现 ({prefix})",
            "type": "DEPENDENT",
            "key": f"hpe.{p}.discovery",
            "delay": "0",
            "preprocessing": [{"type": "PROMETHEUS_TO_JSON",
                               "parameters": [f'{{__name__="hpe_{prefix}_info"}}']}],
            "master_item": {"key": "hpe.metrics"},
            "lld_macro_paths": [
                {"lld_macro": "{#TAG}", "path": '$.labels["tag"]'},
                {"lld_macro": "{#NAME}", "path": '$.labels["element_name"]'},
                {"lld_macro": "{#SERIAL}", "path": '$.labels["serial"]'},
            ],
            "item_prototypes": protos,
            "description": f"从 hpe_{prefix}_info 指标发现所有 {cname} 实例。",
        }
        if prefix == "StoragePool":
            rule["graph_prototypes"] = [discovery_graph]
        discovery_rules.append(rule)

    template = {
        "uuid": uid("template"),
        "template": TEMPLATE,
        "name": TEMPLATE,
        "description": ("HPE 3PAR / Primera / Alletra 9000 硬件健康监控模板，"
                        "对接 hpe-storage-smis-exporter（SMI-S/WBEM 协议，端口 9101）。\n"
                        "接入步骤：\n"
                        "1. 在 Zabbix 创建主机（agent 接口可留空，接口类型任意）\n"
                        "2. 链接本模板，配置宏：{$EXPORTER_HOST}=exporter 所在主机 IP，"
                        "{$EXPORTER_PORT}=exporter 端口（默认 9101）\n"
                        "3. 一个主机对应一个 exporter 进程 = 一台阵列\n"
                        "注意：oper=10(Stopped, 如 NetworkPort 板载网口) 与 oper=13"
                        "(Power Save, 如 SASPort/FCPort) 为良性状态，触发器类无关地"
                        "限定 3-7 区间已排除；ComputerSystem/StorageSystem/DiskDrive/"
                        "PCICard/PhysicalMemory 仅 _oper 无 _health，依赖 oper 触发器。"),
        "groups": [{"name": "Templates/Storage devices"}],
        "macros": [
            {"macro": "{$EXPORTER_HOST}", "value": "127.0.0.1",
             "description": "hpe-storage-smis-exporter 所在主机 IP"},
            {"macro": "{$EXPORTER_PORT}", "value": "9101",
             "description": "hpe-storage-smis-exporter HTTP 端口"},
            {"macro": "{$POOL_USAGE_THRESHOLD}", "value": "80",
             "description": "存储池使用率告警阈值 (%)"},
        ],
        "valuemaps": [
            {"uuid": uid("valuemap:health"), "name": "HPE CIM HealthState",
             "mappings": [{"value": v, "newvalue": n} for v, n in HEALTH_MAP]},
            {"uuid": uid("valuemap:oper"), "name": "HPE CIM OperationalStatus",
             "mappings": [{"value": v, "newvalue": n} for v, n in OPER_MAP]},
            {"uuid": uid("valuemap:up"), "name": "HPE Connection State",
             "mappings": [{"value": "1", "newvalue": "UP 正常"}, {"value": "0", "newvalue": "DOWN 断连"}]},
        ],
        "items": [master, up],
        "discovery_rules": discovery_rules,
    }

    return {
        "zabbix_export": {
            "version": "7.0",
            # NOTE: Zabbix 7.0 template YAML has NO top-level "groups"/"date"
            # tags — host groups are defined inside each template (name only).
            "templates": [template],
        }
    }


if __name__ == "__main__":
    import sys
    import yaml
    doc = build()
    yaml.safe_dump(doc, sys.stdout, allow_unicode=True, sort_keys=False,
                   default_flow_style=False, width=1000)
