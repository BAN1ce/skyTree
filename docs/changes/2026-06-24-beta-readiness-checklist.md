# SkyTree Beta Readiness Checklist

## 目标

把 SkyTree 收敛到“代码和仓库产物已经为 beta 上线做好准备”的状态。

## 当前基线

- `cmd/main.go` 只保留启动编排与退出路径。
- 配置校验支持 beta profile。
- 维护中的部署路径是 `deploy/docker` 下的 docker-compose 三节点集群（haproxy + 3 节点 + Scylla）；Kubernetes 资产不在当前维护面。
- 健康探针已拆分为 `/health/liveness`、`/health/readiness`、`/health/startup`。

## 发布前必做（与实际 Makefile target 对齐）

- 运行 `make test-configs`
- 运行 `make test-beta-assets`
- 运行 `make test-unit`
- 运行 `make test-race-core`
- 运行 `make test-integration-scylla`（Scylla delivery E2E，由 docker-compose 起 `scylla`/`scylla-init`）
- 运行 `make test-distributed-smoke`（基于 `deploy/docker` 的三节点故障注入 smoke：`dc-leader-kill-recovers`、`dc-node-rejoin-accepts-new-traffic`）
- 运行 `make beta-check`（聚合门禁：`ci` + `test-beta-assets` + `test-integration-scylla` + `test-distributed-smoke`，需要 Docker）

> `make test-distributed-full` 覆盖更完整的故障注入场景，默认不纳入 `beta-check`；需要完整验收时单独运行。
> 原计划中的 K8s `make test-distributed` 未作为维护面落地。当前实现基于 `deploy/docker`，方案见
> `docs/changes/2026-06-29-distributed-fault-injection-docker-compose-plan.md`。

## Beta 代码准入标准

- 不允许 beta profile 使用 `cluster.grpc.allow_insecure=true`
- 不允许集群配置缺少 `cluster.data_dir`
- 启用 mTLS 的 TLS block 必须带 `ca_file`
- Console 默认关闭，启用时必须显式提供凭据
- docker-compose 部署模板（`deploy/docker/config/skytree.cluster.yaml`、`haproxy.cfg`）必须保留 TLS/ACL 配置挂载位
