# Changelog

All notable changes to this project are documented here, following [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [0.1.1] - 2026-12-05

### Changed

- HTTP 服务增加四个超时：`ReadHeaderTimeout` 5s、`ReadTimeout` 10s、`WriteTimeout` 60s（大于 30s 采集超时）、`IdleTimeout` 60s，防止慢连接长期占用服务 goroutine。
- `/metrics` 增加抓取限流：5 秒内的重复抓取回放上次采集结果（不触发新的 CIM 枚举），正常 30s+ 抓取间隔不受影响；监听地址仍为 `:9101`，不引入认证。
- 采集链路重构：4 个 worker 各自持有独立 WBEM 连接并行枚举，去掉每轮抓取的额外探活请求；枚举结果仍按原类顺序汇总，tag 去重语义不变。
- 单次抓取增加 30 秒整体超时；并发抓取合并为一次 in-flight 采集（single-flight），避免请求堆积与阵列负载放大；超时时输出已采集到的部分指标。
- CIM 响应体读取增加 64 MiB 上限，WBEM 请求绑定 context，抓取取消时立即中止 HTTP。
- Descriptor 在构造时一次性生成，避免并发抓取读写共享 map；缺失 descriptor 时不再 panic。

## [0.1.0] - 2026-11-29

### Added

- 基于 SMI-S/WBEM（HTTPS 5989）采集 HPE 3PAR / Primera / Alletra 9000 硬件健康、运行状态、CPG 容量与电池指标，无需 SSH。
- 自动发现 `root/tpd` 与 `root/PG_Interop` 中带实例的 CIM 类；`tag` 去重避免重复样本导致抓取失败。
- Prometheus `/metrics` 与 `/healthz` 端点；YAML 配置 + CLI 参数（CLI 优先）。
- Zabbix 7.0 模板（HTTP_AGENT + 16 条 LLD + 触发器），附生成器与语义校验脚本。
- systemd 模板 unit（`hpe-exporter@.service`）与幂等部署脚本。
- 多阵列部署、故障语义与官方 exporter 对比说明。

### Changed

- 默认生成的二进制文件名改为 `hpe-storage-smis-exporter`（与仓库目录一致），Go module 路径同步更新；README、systemd unit 与部署脚本已适配，旧名进程仍可被清理。
- YAML 配置示例与文档中的地址、账号、序列号全部替换为占位值；文档不再包含生产主机名与真实凭据。

### Fixed

- Zabbix 7.0 模板导入格式问题（date / groups / graph_item uuid / item host 引用 / type:SUM / UUIDv4）已修复并经实机导入验证。

[0.1.0]: https://github.com/charlesqing/hpe-storage-smis-exporter/releases/tag/v0.1.0
