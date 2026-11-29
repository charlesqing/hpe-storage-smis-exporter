# Changelog

All notable changes to this project are documented here, following [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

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
