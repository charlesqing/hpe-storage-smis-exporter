# systemd 托管部署

将 10 个手动拉起的 `hpe-storage-smis-exporter` 进程（nohup，PPID=1，崩溃不自愈）迁移为 systemd 托管实例。采用**模板 unit**（`hpe-exporter@.service`）——一个文件派生 10 个实例，等价于 10 个独立 unit 文件。

## 文件

| 文件 | 说明 |
|---|---|
| `hpe-exporter@.service` | 模板 unit，`%i` = 阵列配置名；崩溃 10 秒自动重启 |
| `deploy.sh` | 幂等部署脚本：装文件 → 杀旧进程 → 起实例 → 逐个验证 |

## 实例与端口对应

| 端口 | 实例（=yaml 文件名） | | 端口 | 实例 |
|---|---|---|---|---|
| 9101 | array-01 | | 9106 | array-06 |
| 9102 | array-02 | | 9107 | array-07 |
| 9103 | array-03 | | 9108 | array-08 |
| 9104 | array-04 | | 9109 | array-09 |
| 9105 | array-05 | | 9110 | array-10 |

> 上表为示例命名；实际实例名必须与 `/opt/hpe-exporter/conf/` 下的 yaml 文件名一致，并按端口顺序修改 `deploy.sh` 中的 `ARRAYS`。

## 部署步骤

> 示例环境：exporter 服务器 `exporter-host`，旧部署目录 `/opt/hpe-3par-exporter`（旧二进制 + 10 个 yaml + nohup 启动）。以下命令中的主机名、实例名与路径均为示例，其它环境按实际替换。

### 前置准备

| 需要的东西 | 来源 | 说明 |
|---|---|---|
| 新编译的二进制 | 仓库根目录 `hpe-storage-smis-exporter`（`GOOS=linux GOARCH=amd64 go build -ldflags="-s -w"`） | 上传前后用 `sha256sum` 比对，确保传输完整 |
| `deploy/systemd/` 目录 | 本仓库 | 含 unit 模板 + 部署脚本 |
| 旧配置文件（10 个 yaml） | 服务器旧目录 | 一般无需上传，服务器上已有（见下一步定位） |

### 第 1 步：定位服务器上的旧配置目录

旧 nohup 进程的配置在各自启动时的工作目录，任选一个运行中进程的 PID 查询：

```bash
ps -ef | grep hpe-storage-smis-exporter        # 拿到任意一个 PID
ls -l /proc/<PID>/cwd                     # 输出即旧配置目录，如 /opt/hpe-3par-exporter
ls /opt/hpe-3par-exporter/                # 确认里面有 10 个 <阵列名>.yaml
```

### 第 2 步：从本机（Windows Git Bash）上传到服务器 /tmp

> 以下命令中 `<repo>` 指本仓库的本地路径，`exporter-host` 指实际 exporter 服务器主机名。

```bash
# 二进制（scp 会丢失执行位，服务器上需 chmod +x，见第 4 步）
scp <repo>/hpe-storage-smis-exporter root@exporter-host:/tmp/hpe-new-binary/

# 部署脚本目录
scp -r <repo>/deploy/systemd root@exporter-host:/tmp/hpe-deploy/
```

> 陷阱记录：scp 目标路径不存在时会自动建成**目录**。上传后用 `ls -l /tmp/hpe-new-binary/` 确认里面是 `hpe-storage-smis-exporter` 文件本身，第 4 步要传**文件完整路径**而不是目录。

### 第 3 步：服务器上执行部署

```bash
cd /tmp/hpe-deploy/systemd
chmod +x deploy.sh
./deploy.sh /opt/hpe-3par-exporter /tmp/hpe-new-binary/hpe-storage-smis-exporter
#           └─ 参数1：旧配置所在目录          └─ 参数2：新二进制的完整文件路径
```

### 第 4 步：确认部署结果

脚本按顺序执行 4 个动作，全部幂等（重复执行安全）：

1. **装文件**：二进制 → `/opt/hpe-exporter/bin/`（0755）；10 个 yaml → `/opt/hpe-exporter/conf/`（0600，内含 SMI-S 凭据）；unit → `/etc/systemd/system/`
2. **停旧进程**：`pkill` 用正则 `hpe-storage(-smis)?-exporter --config` 同时匹配旧名与新名的 nohup 进程（此时 metrics 约 10 秒空窗）
3. **起新实例**：`daemon-reload` + 逐个 `enable --now hpe-exporter@<阵列名>`
4. **逐实例验证**：`systemctl is-active` + `curl :<端口>/metrics` 必须包含 `hpe_up`

**成功标准**——输出 10 行 `OK`：

```
OK   array-01      :9101
OK   array-02      :9102
...（共 10 行）
-- all 10 instances deployed
```

**排障**：出现 `FAIL <阵列名> :<端口>` 时：

```bash
journalctl -u hpe-exporter@<阵列名> -n 50 --no-pager     # 看该实例日志（常见：yaml 端口冲突/阵列不可达）
ss -tlnp | grep -E '910[1-9]|9110'                       # 检查端口是否被残留进程占用
```

修复后重跑 `./deploy.sh ...` 即可（幂等，已 OK 的实例会原样跳过重建）。

### 第 5 步：清理旧部署

确认 10 个实例全部 OK 后执行：

```bash
# 服务器上
rm -f /opt/hpe-3par-exporter/yaml-bak.tar.gz /opt/hpe-3par-exporter/nohup.out   # 含明文密码/旧日志
rm -rf /opt/hpe-3par-exporter                                                    # 旧目录（含旧二进制）
rm -rf /tmp/hpe-deploy /tmp/hpe-new-binary                                       # 部署临时文件

# 本机（Windows）：删除 Downloads 里的 yaml-bak.tar（含明文密码）
```

### 批量启用开机自启

```bash
systemctl enable 'hpe-exporter@*'     # deploy.sh 已做过，重复执行无害
ls /etc/systemd/system/multi-user.target.wants/ | grep -c '^hpe-exporter@'   # 验证 = 10
```

## 日常运维

**实例命名规则**：`@` 后面的实例名必须与 `/opt/hpe-exporter/conf/` 下的 yaml 文件名（去掉 `.yaml` 后缀）完全一致，例如 `hpe-exporter@array-07`。

### 启动 / 停止 / 重启

```bash
# 单个启动
systemctl start hpe-exporter@array-03

# 全部批量启动
systemctl start 'hpe-exporter@*'

# 批量启动指定几台（花括号展开）
systemctl start hpe-exporter@{array-03,array-09,array-10}

# 停止 / 重启
systemctl stop    hpe-exporter@array-03       # 单台停止
systemctl restart hpe-exporter@array-09        # 单台重启
systemctl restart 'hpe-exporter@*'                  # 全部重启（替换二进制后必做）
```

### 状态与日志

```bash
systemctl status  hpe-exporter@array-03       # 单实例状态
systemctl list-units 'hpe-exporter@*' --no-pager    # 全部实例一览
journalctl -u hpe-exporter@array-03 -f        # 跟单个实例日志
journalctl -u 'hpe-exporter@*' -n 50 --no-pager     # 全部实例最近 50 行
journalctl -u 'hpe-exporter@*' -p err --no-pager    # 只看错误
```

### 健康抽查

```bash
# 数一下 running 实例数（应为 10）
systemctl list-units 'hpe-exporter@*' --no-pager | grep -c running

# 抽查任意端口的 /metrics 是否出数
curl -s http://localhost:9103/metrics | grep '^hpe_up'
```

### 开机自启

```bash
# 一次性批量启用全部实例开机自启（通配符由 shell 展开为 10 个实例名，幂等可重复执行）
systemctl enable 'hpe-exporter@*'

# 单个启用（新增阵列实例时用）
systemctl enable hpe-exporter@array-03

# 验证方式一：is-enabled 不支持通配符，需用花括号展开为显式实例名（10 行 enabled）
systemctl is-enabled hpe-exporter@{array-01,array-02,array-03,array-04,array-05,array-06,array-07,array-08,array-09,array-10}

# 验证方式二（推荐）：统计自启链接数，应为 10
ls /etc/systemd/system/multi-user.target.wants/ | grep -c '^hpe-exporter@'

systemctl disable hpe-exporter@array-03       # 某台下线时禁用自动启动
systemctl is-enabled hpe-exporter@array-03    # 查看单个是否启用
```

> `enable` 只影响开机自启，不改变当前运行状态；deploy.sh 部署时已批量 `enable --now`，正常情况下无需再执行。

## 新增 / 下线一台阵列

- **新增**：把 `<阵列名>.yaml` 放入 `/opt/hpe-exporter/conf/`，然后 `systemctl enable --now hpe-exporter@<阵列名>`，Prometheus 侧加对应 job。
- **下线**：`systemctl disable --now hpe-exporter@<阵列名>`，删除对应 yaml 与 Prometheus job。

## 注意

- **Prometheus / Zabbix 无需任何改动**：端口、指标语义完全不变，只是进程从 nohup 变 systemd。
- 配置文件含明文 SMI-S 密码：脚本已设 600；**不要把 yaml-bak.tar 留在个人电脑**。
- 替换二进制：覆盖 `/opt/hpe-exporter/bin/hpe-storage-smis-exporter` 后 `systemctl restart 'hpe-exporter@*'`。
- 部署/重启间隙约 10 秒 metrics 空窗，Prometheus `up=0` 与 Zabbix nodata 告警单次可忽略。
