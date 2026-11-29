# Zabbix 接入模板 — 使用说明

对接 [hpe-storage-smis-exporter](../../README.md) 的 Zabbix 7.0 监控模板，模式参照 Dell PowerStore exporter 的官方 Zabbix 模板：

```
HTTP_AGENT 主项（/metrics 全量抓取，5 分钟）
        │
        ├── hpe.up                  连接状态依赖项（DISASTER 告警）
        ├── 16 个 PROMETHEUS_TO_JSON LLD 规则（每组件类一条）
        │       └── PROMETHEUS_PATTERN 依赖项原型（health / oper / 名称 / 序列号…）
        │               └── 触发器原型按实例告警
        └── nodata(30m) 采集中断兜底
```

## 文件清单

| 文件 | 说明 |
|---|---|
| `zbx_hpe_storage_template.yaml` | 模板本体（Zabbix 7.0 导出格式，1886 行），直接导入 Zabbix |
| `gen_template.py` | 生成器脚本。修改指标定义后运行 `python gen_template.py > zbx_hpe_storage_template.yaml` 重新生成 |
| `validate_template.py` | 校验脚本（编码了 14 份生产样本的全部语义规则），生成后运行 `python validate_template.py` 必须全绿再导入 |

## 模板规模

- **1 个 HTTP_AGENT 主项**：`hpe.metrics`，TEXT，history 1 天，timeout 60s
- **1 个连接状态项**：`hpe.up`
- **16 个 LLD 发现规则**：每组件类一条，从 `hpe_<组件>_info` 自动发现实例（宏 `{#TAG}` / `{#NAME}` / `{#SERIAL}`）
- **66 个 item 原型** + **31 个触发器**（原型 29 + 顶层 2）+ **1 个存储池容量趋势图原型**
- **120 个 UUID** 全部为 UUIDv4 格式（由 uuid5 确定性生成后修补版本位），重复导入不产生重复对象

## 接入步骤

1. **部署 exporter**：在能访问阵列 SMI-S 端口（HTTPS :5989）的主机上运行 `hpe-storage-smis-exporter`，一台阵列一个进程（默认 HTTP 端口 9101）。
2. **导入模板**：Zabbix Web → *Data collection → Templates → Import*，选择 `zbx_hpe_storage_template.yaml`（Zabbix ≥ 7.0）。
3. **创建主机**：一台阵列一个 Zabbix 主机。接口类型任意（无 Zabbix agent 也可），可留空接口——模板只走 HTTP 采集。
4. **链接模板**，按需配置宏：

   | 宏 | 默认值 | 说明 |
   |---|---|---|
   | `{$EXPORTER_HOST}` | `127.0.0.1` | exporter 所在主机 IP |
   | `{$EXPORTER_PORT}` | `9101` | exporter HTTP 端口 |
   | `{$POOL_USAGE_THRESHOLD}` | `80` | 存储池使用率告警阈值（%） |

5. **验证**（约 5 分钟后）：
   - *Monitoring → Latest data* 过滤 `hpe.`：`HPE SMI-S Metrics Raw`、`hpe.up=1` 应有数据；
   - 每条 LLD 规则发现的实例数应与 `/metrics` 中对应 `_info` 指标条数一致；
   - 若无数据，先在 Zabbix server 上 `curl http://<EXPORTER_HOST>:<PORT>/metrics` 验证连通性。

## 告警语义

### 顶层告警

| 触发器 | 条件 | 级别 |
|---|---|---|
| exporter 与阵列连接中断 | `hpe_up = 0` | **DISASTER** |
| 指标采集不到数据 | `nodata(hpe.metrics, 30m)` | HIGH |

### 组件级触发器原型

| 类别 | 表达式 | 覆盖组件 | 级别 |
|---|---|---|---|
| 健康状态异常 | `_health <> 5`（≠OK） | 11 个有 `_health` 的类 | Battery/CagePowerSupply/NodePowerSupply/NodeSystem/PhysicalDiskDrive/PhysicalPackage/StoragePool/ComputerSystem 外围类为 HIGH，DiskDrive/FCPort/Fan/NetworkPort/SASPort 为 AVERAGE |
| 运行状态故障 | `_oper >= 3 and _oper <= 7` | 全部 16 个类 | ComputerSystem/StorageSystem 为 HIGH，其余同上 |
| 存储池使用率 | `usage > {$POOL_USAGE_THRESHOLD}` | StoragePool | WARNING |
| 存储池容量数据异常 | `total = 0`（provider 异常） | StoragePool | INFO |

**故障值域**（CIM 标准，值映射表已配好）：

- `_health`：5=OK；10=Degraded；15/20/25/30=轻/重/关键/不可恢复故障——除 5 外全部告警
- `_oper`：3=Degraded、4=Stressed、5=Predictive Failure、6=Error、7=不可恢复——区间 3-7 触发告警

### 已排除的良性状态（14 份生产样本校准，勿改）

- `_oper = 10`（Stopped）：全部阵列的 NetworkPort 板载网口系统性处于此状态
- `_oper = 13`（OK, Power Save）：SASPort / FCPort 端口省电空闲状态
- `_oper = 0/1/2`（Unknown/Other/OK）：不告警

触发器是**类无关**的 3-7 区间判定，以上值对任何组件类都不产生告警。

### 无 `_health` 的组件类（provider 不填充 HealthState）

ComputerSystem（存储阵列）、DiskDrive（内部 SSD/缓存盘）、PCICard、PhysicalMemory、StorageSystem——这 5 个类只有 `_oper` 通道，故障告警完全依赖 oper 触发器。

### 可选指标自动丢弃（DISCARD_VALUE）

电池剩余容量/电压、存储池已分配容量/超配比/使用率——provider 对多数阵列系统性不填这些属性，取不到值时依赖项自动丢弃该次采集，不产生 unsupported 噪音（共 5 处）。

## 实战对照：故障样本阵列（array-03）

2026-11 生产样本（该阵列 ComputerSystem/StorageSystem `_oper=3`、cage0 `_health=10`/`_oper=3`），模板预期产生**恰好 4 条 HIGH 告警**：

| 告警 | 来源 |
|---|---|
| [system] 存储阵列: 运行状态故障 (Degraded) | ComputerSystem oper=3 |
| [system] 存储系统: 运行状态故障 (Degraded) | StorageSystem oper=3 |
| [cage0] 硬盘笼/机箱: 健康状态异常 (Degraded/Warning) | PhysicalPackage health=10 |
| [cage0] 硬盘笼/机箱: 运行状态故障 (Degraded) | PhysicalPackage oper=3 |

同时其余 4 台健康阵列（含 SASPort oper=13、NetworkPort oper=10、total=0 池）**零误报**——该校验已固化在 `validate_template.py` 的故障样本回放断言中。

## 常见问题

- **Q：某个实例的 item 一直 unsupported？**
  A：仅 5 个可选指标（电池容量/电压、池 subscribed/ratio/usage）允许丢弃；health/oper/名称/序列号是必有指标，unsupported 说明 master item 没抓到数据或该实例已从 `_info` 消失，检查 `hpe.metrics` 状态。
- **Q：池使用率为什么不显示？**
  A：`total=0` 的池 provider 不输出 usage/subscribed/ratio（模板已配 DISCARD_VALUE），且 total=0 会触发 INFO 级"provider 数据异常"提醒。
- **Q：导入了旧版本模板如何升级？**
  A：同名模板直接 Import 覆盖（UUID 确定性生成，升级不换对象）；新发现的宏改动需在主机上重新覆盖。
- **Q：如何调整告警级别/阈值？**
  A：改 `gen_template.py` 中 `CLASSES` 表的 `alert_prio` 或宏默认值 → 重新生成 → `validate_template.py` 全绿后导入。

## 重新生成与校验

```bash
python gen_template.py > zbx_hpe_storage_template.yaml
python validate_template.py   # 必须输出 ALL CHECKS PASSED
```

校验脚本断言：120 UUID 唯一且为 UUIDv4 格式、16 LLD 过滤器正确、health/oper 触发器数量与区间、良性值 0/1/2/10/13 全静默、DISCARD_VALUE 恰好 5 处、值映射覆盖全部实测值域、故障样本回放 4 条 HIGH——全部源自 14 份生产样本（5 台阵列，2026-11）的实测结论。

## 与 PowerStore 模板的差异

| 维度 | PowerStore | 本模板 |
|---|---|---|
| 端点 | 每组件一个 URL（9 个主项） | 单一 `/metrics`（1 个主项），预处理层过滤 |
| 实例标签 | `IP="{$PST_IP}"` 过滤多阵列 | 单进程单阵列，无需过滤 |
| 格式版本 | 6.0 | 7.0 |
| oper 良性值 | 不涉及 | 类无关排除 10/13 |
