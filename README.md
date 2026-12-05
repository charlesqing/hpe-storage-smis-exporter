# HPE Storage SMI-S Exporter

[![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8)](https://go.dev/)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](LICENSE)
[![Prometheus](https://img.shields.io/badge/Prometheus-exporter-E6522C)](https://prometheus.io/docs/instrumenting/exporters/)

基于 **SMI-S** 标准协议（WBEM/CIM-XML）的 HPE 存储阵列 Prometheus 监控采集器。

**兼容阵列：**
- ✅ HPE 3PAR（OS 3.3.1+）
- ✅ HPE Primera（OS 4.0+）
- ✅ HPE Alletra 9000（OS 9.3+）

> 以上阵列共享同一套 3PAR OS / Primera OS 代码库，均内置 SMI-S Provider（CIM 服务器），通过 `startcim` 命令启用。

## 特性

- 纯 SMI-S 协议采集，仅需 HTTPS 5989 端口，**无需 SSH**
- 单二进制文件部署，**零运行时依赖**
- 输出硬件健康、状态、容量与电池指标，覆盖以下组件：

| 组件 | TPD 类 |
|---|---|
| 存储系统 | `TPD_StorageSystem` |
| 存储阵列 | `TPD_ComputerSystem` |
| 控制器节点 | `TPD_NodeSystem` |
| 存储池/CPG | `TPD_DynamicStoragePool` |
| 硬盘笼/机箱 | `TPD_DriveCage` |
| 硬盘 | `TPD_DiskDrive` |
| SSD/缓存盘 | `TPD_IDEDrive` |
| 笼位电源 | `TPD_CagePowerSupply` |
| 节点电源 | `TPD_NodePowerSupply` |
| 电池 | `TPD_Battery` |
| 风扇 | `TPD_Fan` |
| 内存 | `TPD_PhysicalMemory` |
| SAS 端口 | `TPD_SASPort` |
| FC 端口 | `TPD_FCPort` |
| 以太网端口 | `TPD_EthernetPort` |
| PCI 卡 | `TPD_PCICard` |

## 部署方式

### 1. 编译二进制

```bash
# Linux amd64
GOOS=linux GOARCH=amd64 go build -o hpe-storage-smis-exporter .

# 精简版（去除调试信息，体积约 8MB）
GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o hpe-storage-smis-exporter .
```

### 2. 运行

```bash
./hpe-storage-smis-exporter \
  --hp_ip 192.0.2.10 \
  --hp_user smis_ro \
  --hp_password CHANGE_ME
```

### 3. Prometheus 配置

在 `prometheus.yml` 中添加：

```yaml
scrape_configs:
  - job_name: 'hpe_storage'
    scrape_interval: 60s
    static_configs:
      - targets: ['<运行 exporter 的 IP>:9101']
```

### 4. 验证

```bash
# 健康检查
curl http://<exporter_ip>:9101/healthz
# → ok

# 查看指标
curl http://<exporter_ip>:9101/metrics
```

> **生产环境推荐 systemd 托管**：模板 unit 一份文件派生多实例（崩溃自动重启、开机自启、日志进 journald），含单/批量启停运维命令。见 [`deploy/systemd/README.md`](deploy/systemd/README.md)。

## 命令行参数

| 参数 | 默认值 | 说明 |
|---|---|---|
| `--hp_ip` | — | **必填** 存储阵列管理 IP |
| `--hp_user` | — | **必填** SMI-S 用户名 |
| `--hp_password` | — | **必填** SMI-S 密码 |
| `--hp_port` | `5989` | SMI-S HTTPS 端口 |
| `--hp_namespace` | （空） | SMI-S 命名空间。留空时在 `root/tpd` 与 `root/PG_Interop` 中自动发现；指定后会在该命名空间内自动发现有实例的类 |
| `--tls-skip-verify` | `true` | 跳过 TLS 证书校验。生产环境建议设为 `false` 启用证书验证 |
| `--port` | `9101` | Exporter HTTP 监听端口 |
| `--config` | （空） | YAML 配置文件路径。文件中的值可被对应的 CLI 参数覆盖 |

### HTTP 服务端行为

- `/metrics` 绑定 `:9101`（由 `--port` 控制），不要求认证；如需对外暴露建议在前置反向代理层做访问控制。
- 服务端超时：读请求头 5s、读完整请求 10s、写响应 60s（大于 30s 采集超时）、空闲连接 60s。
- 抓取限流：5 秒内重复抓取会回放上一次采集结果，不重复访问存储阵列。Prometheus/Zabbix 默认 30s+ 抓取间隔不会触发；端点无认证，请勿将其暴露到不受信任的网络。

## YAML 配置文件

可将命令行参数写入 YAML 文件，避免每次手动输入：

```yaml
# config.yaml
hp_ip: 192.0.2.10       # 示例地址（RFC 5737 文档段），替换为实际阵列管理 IP
hp_port: 5989
hp_user: smis_ro        # 建议使用只读专用账号
hp_password: CHANGE_ME  # 请勿提交真实凭据
# tls_skip_verify: false   # 可选，默认为 true
# hp_namespace: ""          # 可选，留空自动发现
# port: 9101               # 可选，默认为 9101
```

启动方式：

```bash
./hpe-storage-smis-exporter --config config.yaml
```

> **优先级**：命令行参数 > YAML 配置文件 > 程序默认值。即命令行指定的值会覆盖 YAML 中的同名配置。

## 输出指标

每个硬件组件通过 `tag` 标签唯一标识。`tag` 按优先级自动选取 `DeviceID / Name / Tag / ElementName / SerialNumber` 中首个非空字段；字段全空时依次编号为 `unknown_0, unknown_1, …`。重复 tag 自动追加 `_1, _2` 后缀（后缀会跳过已被占用的值）。去重范围为**同一指标前缀下的所有 CIM 类**——例如 `root/tpd` 的 `TPD_ComputerSystem` 与 `root/PG_Interop` 的 `CIM_ComputerSystem` 同属 `hpe_ComputerSystem_*` 指标，两者报告同一部件时第二方自动获得 `_1` 后缀，确保不会产生重复样本导致 Prometheus 拒绝整个 scrape。

每个组件额外提供 `_info` 指标，携带 `element_name` 和 `serial` 元数据标签，可通过 PromQL `group_left()` 关联查询。

### 硬件健康指标（16 个组件 × 2 = 32 个）

| 指标 | 组件 |
|---|---|
| `hpe_StorageSystem_health` / `_oper` | 存储系统 |
| `hpe_ComputerSystem_health` / `_oper` | 存储阵列 |
| `hpe_NodeSystem_health` / `_oper` | 控制器节点 |
| `hpe_PhysicalPackage_health` / `_oper` | 硬盘笼/机箱 |
| `hpe_PhysicalDiskDrive_health` / `_oper` | 硬盘 |
| `hpe_DiskDrive_health` / `_oper` | SSD/缓存盘 |
| `hpe_CagePowerSupply_health` / `_oper` | 笼位电源 |
| `hpe_NodePowerSupply_health` / `_oper` | 节点电源 |
| `hpe_Battery_health` / `_oper` | 电池 |
| `hpe_Fan_health` / `_oper` | 风扇 |
| `hpe_PhysicalMemory_health` / `_oper` | 内存 |
| `hpe_SASPort_health` / `_oper` | SAS 端口 |
| `hpe_FCPort_health` / `_oper` | FC 端口 |
| `hpe_NetworkPort_health` / `_oper` | 以太网口 |
| `hpe_PCICard_health` / `_oper` | PCI 卡 |
| `hpe_StoragePool_health` / `_oper` | 存储池/CPG |

### 组件元数据指标（16 个 `_info` 指标）

每组组件提供 `hpe_<组件>_info` 指标，值为 `1`，携带以下标签：

| 标签 | 来源 | 说明 |
|---|---|---|
| `tag` | 自动选取 | 与对应 `_health`/`_oper` 的 `tag` 一致，用于关联 |
| `element_name` | `ElementName` | 组件显示名称（如 `SSD_r1`、`Battery`） |
| `serial` | `SerialNumber` | 组件序列号（部分类可能为空） |

**PromQL 关联示例**：将 `_health` 与 `_info` 关联后按显示名称查看：
```promql
hpe_Fan_health * on(tag) group_left(element_name) hpe_Fan_info
```
```promql
{hpe_Battery_health} != 5 and on(tag) hpe_Battery_info{element_name="Battery"}
```

### `_health` 值含义（CIM HealthState 标准）

| 值 | 含义 |
|---|---|
| `0` | Unknown — 未知 |
| `5` | **OK** — 正常 |
| `10` | **Degraded/Warning** — 降级/需关注 |
| `15` | Minor Failure — 轻微故障 |
| `20` | Major Failure — 严重故障 |
| `25` | Critical Failure — 关键故障 |
| `30` | Non-Recoverable Error — 不可恢复 |

> 建议告警规则：`!= 5` 或 `>= 10`

### `_oper` 值含义（CIM OperationalStatus 标准）

| 值 | 含义 |
|---|---|
| `0` | Unknown |
| `1` | Other |
| `2` | OK |
| `3` | Degraded |
| `4` | Stressed |
| `5` | Predictive Failure |
| `6` | Error |
| `7` | Non-Recoverable Error |
| `10` | Stopped |
| `13` | OK, but Power Save |

> `_oper` 是多值数组：CIM 允许一个部件同时处于多个状态（如 `OK` + `In Service`）。本指标取数组中**第一个非 OK 的状态**，若全部为 OK 则取 OK，以确保异常状态不被前导的 OK 掩盖。

### 电池专属（2 个）

| 指标 | 含义 |
|---|---|
| `hpe_Battery_capacity` | 电池剩余容量 |
| `hpe_Battery_voltage` | 电池电压 |

### 存储池容量指标（5 个）

| 指标 | 含义 |
|---|---|
| `hpe_StoragePool_health` / `_oper` | CPG 健康度/状态（已在硬件健康中列出） |
| `hpe_StoragePool_total_capacity_bytes` | CPG 总容量（`TotalManagedSpace`） |
| `hpe_StoragePool_free_capacity_bytes` | CPG 剩余容量（`RemainingManagedSpace`） |
| `hpe_StoragePool_subscribed_capacity_bytes` | CPG 已分配容量（`SubscribedCapacity`） |
| `hpe_StoragePool_usage_percent` | CPG 使用率 (%)，= `(total - free) / total × 100` |
| `hpe_StoragePool_overprv_ratio` | CPG 超配比，= `subscribed / total` |

> 容量属性与公式依据 HPE 3PAR CIM API：`TotalManagedSpace = RemainingManagedSpace + TPD_AllocatedFromStoragePool`。`SubscribedCapacity` 可超过物理容量（精简配置超配），故 `overprv_ratio` 可大于 1。

### 连接健康（1 个）

| 指标 | 含义 |
|---|---|
| `hpe_up{target="<array_ip>"}` | Exporter 与存储阵列的连接状态（1=正常, 0=断连） |

> 将 `hpe_up == 0` 或 `absent(hpe_up)` 作为告警规则，可及时发现连接中断。配合 Prometheus `for: 2m` 可避免抖动误报。

### 输出示例

```
# HELP hpe_ComputerSystem_health Health State of ComputerSystem
# TYPE hpe_ComputerSystem_health gauge
hpe_ComputerSystem_health{tag="ARRAY-01"} 5

# HELP hpe_ComputerSystem_info Metadata for ComputerSystem
# TYPE hpe_ComputerSystem_info gauge
hpe_ComputerSystem_info{element_name="ARRAY-01",serial="",tag="ARRAY-01"} 1

# HELP hpe_StoragePool_overprv_ratio Overprovisioning Ratio
# TYPE hpe_StoragePool_overprv_ratio gauge
hpe_StoragePool_overprv_ratio{tag="SSD_r1"} 3.5

# HELP hpe_PhysicalDiskDrive_oper Operational Status of PhysicalDiskDrive
# TYPE hpe_PhysicalDiskDrive_oper gauge
hpe_PhysicalDiskDrive_oper{tag="DISK-SERIAL-01-id-0"} 2

# HELP hpe_Battery_health Health State of Battery
# TYPE hpe_Battery_health gauge
hpe_Battery_health{tag="BATTERY-SERIAL-01-ps-0-bat-0"} 5

# HELP hpe_Battery_info Metadata for Battery
# TYPE hpe_Battery_info gauge
hpe_Battery_info{element_name="Battery",serial="BATTERY-SERIAL-01",tag="BATTERY-SERIAL-01-ps-0-bat-0"} 1
```

## 多阵列监控

每台阵列一个 exporter 进程、独立 HTTP 端口，进程间互不影响（单阵列采集卡死不影响其它阵列）——Prometheus 多实例标准模式：

```bash
# 每台阵列一个 YAML 配置（含 port），例如：
./hpe-storage-smis-exporter --config /opt/hpe-exporter/conf/array_a.yaml
```

**生产环境必须用 systemd 模板 unit 托管**（勿用 `&`/nohup 裸跑）：崩溃 10 秒自动重启、开机自启、单/批量启停。部署与运维命令见 [`deploy/systemd/README.md`](deploy/systemd/README.md)——生产现网 10 台阵列（端口 9101-9110，实例名=配置文件名）即以此方式部署：

```bash
systemctl start hpe-exporter@array-03            # 单台启动
systemctl start 'hpe-exporter@*'                 # 全部启动
systemctl enable 'hpe-exporter@*'                # 批量开机自启（幂等）
ls /etc/systemd/system/multi-user.target.wants/ | grep -c '^hpe-exporter@'   # 验证=10
```

Prometheus 配置对应添加多个 target：

```yaml
scrape_configs:
  - job_name: 'hpe_storage_array_a'
    scrape_interval: 30s
    scrape_timeout: 30s
    metrics_path: /metrics
    static_configs:
      - targets: ['exporter_host:9101']
        labels: { array: "array_a" }
  - job_name: 'hpe_storage_array_b'
    scrape_interval: 30s
    scrape_timeout: 30s
    metrics_path: /metrics
    static_configs:
      - targets: ['exporter_host:9102']
        labels: { array: "array_b" }
  - job_name: 'hpe_storage_array_c'
    scrape_interval: 30s
    scrape_timeout: 30s
    metrics_path: /metrics
    static_configs:
      - targets: ['exporter_host:9103']
        labels: { array: "array_c" }
```

## Zabbix 接入

支持通过 Zabbix 7.0 模板直接采集（HTTP_AGENT 抓取 `/metrics`，LLD 自动发现硬件实例，无需 Agent）：

- 模板文件：`templates/zabbix/zbx_hpe_storage_template.yaml`
- 接入步骤、告警语义与校准说明：见 [`templates/zabbix/README.md`](templates/zabbix/README.md)

告警语义已按 5 台阵列、14 份生产样本实测校准：`_oper` 故障值取 3-7，类无关地排除 10(Stopped)/13(Power Save) 良性状态（如 NetworkPort=10、SASPort/FCPort=13）；ComputerSystem/StorageSystem/DiskDrive/PCICard/PhysicalMemory 无 `_health`，依赖 `_oper` 触发器。模板语义经 `templates/zabbix/validate_template.py` 自动校验（含真实故障样本回放：4 条 HIGH 告警、健康阵列零误报）。

## 前提条件

- 存储阵列需启用 SMI-S Provider（SSH 登录后执行 `startcim` 命令启用，`showcim` 查看状态）
- 防火墙需放行 5989 端口（HTTPS）
- Exporter 与存储阵列网络可达
- 建议创建专用 SMI-S 用户，角色为 `browse` 即可

## 兼容性

| 阵列 | OS 版本 | SMI-S 命令 | 验证状态 |
|---|---|---|---|
| HPE 3PAR | OS 3.3.1+ | `startcim` / `showcim` | ✅ 已验证 |
| HPE Primera | OS 4.0+ | `startcim` / `showcim` | ✅ 理论上兼容（TPD 类体系相同） |
| HPE Alletra 9000 | OS 9.3+ | 通过 UI 配置 SMI-S CIM 服务器 | ✅ 理论上兼容 |

> 以上阵列均运行 3PAR OS/Primera OS 代码库，共享相同的 `TPD_*` CIM 类体系（`root/tpd` 命名空间）和标准 `CIM_*` 类（`root/PG_Interop` 命名空间）。Exporter 启动时自动枚举有实例的类，无需手动配置。

### CIM 类与属性校对依据

所有 `TPD_*` 类名、命名空间、属性均依据 HPE 官方文档校对一致：

- **HPE 3PAR CIM API Programming Reference**（[v3.1.2 PDF](https://community.hpe.com/hpesc/public/docDisplay?docId=c03618129&docLocale=en_US)）— 定义全部 `TPD_*` 类与属性
- **HPE GreenLake for Block Storage CIM API**（[MOF 文档](https://support.hpe.com/hpesc/public/docDisplay?docId=sd00006209en_us&page=GUID-D48A12D9-CF8E-4179-8BFB-FB03A3F3D411.html&docLocale=en_US)）— 逐个 `.mof` 文件的类定义
- **第三方实践参考**：[zabbix-hp-3par](https://github.com/aklyuk/zabbix-hp-3par) WBEM 脚本枚举了相同的 14 个 TPD 硬件类

> 注：MOF 文件名 `3PAR_TPDEthPort.mof` 是简称，对应的 CIM **类名**为 `TPD_EthernetPort`（继承自 `CIM_EthernetPort`），两者不冲突。本 Exporter 使用的是正确的类名。

**不支持的阵列**（使用不同协议）：
- HPE Nimble Storage / Alletra 5000/6000 — 使用 REST API（端口 5392），无内置 CIM 服务器
- HPE Alletra Storage MP B10000 — 使用内置 Onboard Exporter 或 SSH+HTTPS

## 架构说明

```
┌──────────────────┐     HTTPS 5989      ┌──────────────────┐
│  3PAR / Primera  │ ◄───────────────── │  SMI-S Exporter  │
│  / Alletra 9000  │    CIM-XML/WBEM    │  (单二进制文件)   │
│  SMI-S Provider  │                    └────────┬─────────┘
└──────────────────┘                             │ :9101
                                                 ▼
                                          ┌──────────────┐
                                          │  Prometheus   │
                                          │  Server       │
                                          └──────────────┘
```

## 与 HPE 官方 Array Exporter 的关系

HPE 官方提供闭源的 [array-exporter](https://github.com/hpe-storage/array-exporter)（v1.0.5），两者定位互补：

| 维度 | 本 Exporter | HPE 官方 Exporter |
|---|---|---|
| 源码 | ✅ **开源** | ❌ 闭源（仅有文档） |
| 协议 | SMI-S/WBEM（:5989） | SSH + REST API（:22/443/5392） |
| 硬件健康 | ✅ **核心功能** | ❌ 不提供 |
| 卷性能(IOPS/延迟) | ❌ 不提供 | ✅ 5分钟滑动平均 |
| 卷空间 | ❌ 不提供 | ✅ CPG + 卷级详情 |
| 授权 | GPLv3（静态链接 GoWBEM） | 需 `--accept-eula` |

**建议同时部署**：本 Exporter 负责硬件健康告警，官方 Exporter 提供卷级性能监控。

## 注意事项

- 密码通过命令行参数传递，建议配合 systemd unit 文件或 Docker 密钥管理使用
- TLS 证书校验默认关闭（`--tls-skip-verify=true`），生产环境建议设为 `false` 并确保阵列配置了有效证书
- 若 `root/PG_Interop` 命名空间不生效，可通过 `--hp_namespace` 指定实际命名空间，Exporter 会在该命名空间内自动发现有实例的类
- 许可证为 **GPLv3**：因静态链接 GoWBEM（GPLv3）库，本 Exporter 发行版须遵循 GPLv3 条款，详见 `LICENSE`
