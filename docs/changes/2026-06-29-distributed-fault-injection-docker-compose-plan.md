---
topic: 分布式故障注入与 CI 门禁补齐计划（docker-compose 方案）
audience: developer,architect,sre
doc_type: how-to,explanation
dependencies:
  - docker compose
  - Gardener cluster runner
  - ScyllaDB
  - mosquitto-clients / Paho
keywords:
  - test-distributed
  - fault-injection
  - docker-compose
  - scylla-e2e
  - wal
  - interop
  - ci-gating
---

# 分布式故障注入与 CI 门禁补齐计划（docker-compose 方案）

日期: 2026-06-29
范围: 把四项分布式/存储/协议验收从“文档声称已完成但实际缺失”收敛到“真实落进 CI”。
关键约束: **统一走 docker-compose（`deploy/docker`），不使用 Kubernetes。** 原计划里的 K8s `make test-distributed`、`make k8s-*` 从未落地，本计划替换之。

<!-- maintained-by: human+ai -->

## 0. 先决条件：文档状态已改为真实（本次已完成）

在动代码之前，先把“声称已完成”的文档改回真实状态。本次已修改：

- `docs/changes/2026-05-22-distributed-mqtt5-production-readiness-plan.md`：状态头、§3.2/§4.2/§5.2 表格、§7 P0 状态、Phase 0 与“建议验证命令”全部从“已建立/已新增 K8s test-distributed”改为“未实现，docker-compose 重做计划中”；并修正 `test-scylla-integration` → `test-integration-scylla`、`test-short` → `test-unit`、`k8s-*` → `docker-*`。
- `docs/changes/2026-06-24-beta-readiness-checklist.md`：基线与“发布前必做”改为真实 docker-compose target；新增 `make test-distributed` 未实现的状态说明。
- `docs/changes/2026-06-24-config-matrix.md`：`deploy/k8s/{local,beta,stress}`（不存在）改为 `deploy/docker/*` 真实部署映射。
- `docs/changes/2026-06-23-mqtt5-compliance-matrix.md`、`docs/changes/mqtt5-spec-coverage.md`：把 `make test-distributed` 标注为“planned，docker-compose，尚未实现”。
- `docs/00-overview.md`、`docs/06-runbook.md`：`make test-short` → `make test-unit`。

真实基线（截至本计划）：

| 能力 | 真实状态 |
| --- | --- |
| `make test-distributed` 三节点故障注入 | **不存在**。Gardener 唯一的 cluster runner 是 K8s（kubectl）实现，scenarios 命名 `k8s-*`，且未接任何 CI。 |
| Scylla delivery E2E | 已存在（`pkg/storage/delivery/scylla_integration_test.go`，`integration,scylla` tag），已在 `make beta-check` 内，但默认 `go test ./...` 会因 build tag/env 被 skip。 |
| WAL 故障注入 | 已存在 2 个用例（`internal/localstate/walsm/engine_test.go`），随 `go test ./...` 运行，但不是显式回归门禁，且缺“commit 后 Update 失败”用例。 |
| 第三方 interop | `scripts/mqtt5_interop_smoke.sh` + `make test-mqtt5-interop` 存在，但默认 `SKYTREE_MQTT5_INTEROP!=1` 直接 `exit 0` 跳过；不在 `ci` 也不在 `release.yml`。 |

## 1. 价值排序与总览

按“能挡住上线事故的价值”排序，逐项验收：

| 序 | 项 | 价值 | 工作量 | 落点 |
| --- | --- | --- | --- | --- |
| (a) | docker-compose 三节点故障注入 + `make test-distributed` | 最高：唯一能证明 leader 切换/宕机/重连下消息语义的门禁 | 大（gardener runner 重写） | `beta-check.yml` 新 job |
| (b) | Scylla E2E 确认非 skip 并进 beta 门禁 | 高：cluster 模式强依赖 Scylla 一致性 | 小（已基本就位，补“非 skip”断言） | `beta-check.yml` |
| (c) | WAL 故障注入回归 | 中高：持久化语义回归保护 | 小（补 1 用例 + 显式 target） | `ci.yml` |
| (d) | 第三方 interop 从可选 smoke 升为 release 门禁 | 中：防 Mosquitto/Paho 兼容性回归 | 中（CI 安装客户端 + 起 broker） | `release.yml` |

实现顺序建议：(c) → (b) → (d) → (a)（先低风险快赢，再做 runner 重写）。下文按价值排序描述。

---

## 2. (a) docker-compose 三节点故障注入 + `make test-distributed`

### 2.1 现状与根因

Gardener 的 `internal/logic/cluster/service.go` 全程依赖 kubectl：`ListNodes`（`kubectl get pods`）、`deletePod`（`kubectl delete pod`）、`waitPodReady`（`kubectl wait`）、`buildK8sPortForwardSpec` + `kubectl port-forward`。`ClusterConfig` 带 `Namespace`/`StatefulSetName`。scenarios（`internal/scenario/cluster.go`）命名为 `k8s-leader-pod-kill-recovers`、`k8s-broker-pod-kill-recovers`、`k8s-same-clientid-fast-reconnect`、`k8s-shared-subscription-processing-rollback`，打 `betaClusterTags()`。这条路径从未接入任何 CI。

**可复用的抽象**：`CommandRunner`/`CommandOutputRunner` 已经把“执行外部命令”抽象出来；`RaftLeaders` 通过节点 HTTP health 端点查询 leader（与编排无关，可直接复用）；`ClusterControl` 接口已是“对节点做故障/恢复”的抽象。需要替换的只是“怎么定位并杀/拉起一个节点”和“怎么寻址单个节点”。

### 2.2 关键设计决策

1. **节点寻址**：docker-compose 默认只有 haproxy 暴露 `1883/9526`，单节点不可直达。新增 CI 专用 override `deploy/docker/docker-compose.ci.yml`，给每个节点发布 host 端口：
   - node1 → `11883`(mqtt)/`19526`(health)，node2 → `21883`/`29526`，node3 → `31883`/`39526`，gateway 仍 `1883`/`9526`。
   - 故障注入与 leader 探测用每节点端口；普通消息收发走 gateway，验证“通过网关仍可达”。
2. **故障动作**：用 `docker compose -f <files> <action> <service>` 取代 kubectl：
   - 杀节点：`kill -s SIGKILL <svc>`（硬杀）或 `stop`（优雅停）；
   - 恢复：`start <svc>` / `up -d <svc>`；
   - 网络抖动/分区（可选增强）：`docker pause`/`unpause`、`docker network disconnect/connect`。
3. **配置模型**：`ClusterConfig` 增加 driver 字段（`k8s`|`compose`）。compose 模式用 `ComposeFiles []string`、`ProjectName`，每个 `BrokerEndpoint` 补 `ServiceName`（已有）和 host 侧 `BrokerURL`/`HealthURL`。保留 K8s 字段以免破坏旧测试（但默认 driver=compose）。
4. **不引入 client-go / docker SDK**：继续走 `CommandRunner` + CLI（`docker`、`docker compose`），保持 runner 可注入、可单测（现有 `service_test.go` 用 fake runner 的模式照搬）。

### 2.3 改动清单

Gardener（`../gardener`）：

- `internal/config/config.go`：`ClusterConfig` 增加 `Driver`、`ComposeFiles`、`ProjectName`；`Default()` 提供 compose 默认值（3 节点 host 端口如上）；`Validate()` 按 driver 分支校验。
- `internal/logic/cluster/service.go`：抽出 `nodeController` 接口（`Kill/Start/Restart/WaitReady/List`），保留 `k8sController`（现有逻辑搬入），新增 `composeController`（`docker compose kill/start/up -d`、`docker compose ps` 解析状态）。`RaftLeaders`/HTTP 探测复用。
- `internal/scenario/cluster.go`：新增 driver 无关场景 `dc-leader-kill-recovers`、`dc-node-kill-recovers`、`dc-recovery-rejoin`、`dc-same-clientid-fast-reconnect`、`dc-shared-subscription-processing-rollback`，复用现有 `verifyNodeKillRecovery`/`runK8sSameClientIDFastReconnect`/`runClusterSharedSubscriptionMemberRejoins` 的断言主体，仅把节点操作改为通过 `ClusterControl`。旧 `k8s-*` 场景保留但移出默认 beta tag。
- `internal/logic/cluster/service_test.go`：用 fake runner 覆盖 compose 动作的命令拼装（断言生成 `docker compose -f ... kill skytree-node1` 等）。
- `Makefile`：`cluster-run` 增加 `--driver compose --compose-file ...` 入参（或新 target `cluster-run-compose`）。

skyTree：

- `deploy/docker/docker-compose.ci.yml`：每节点 host 端口 override（仅 CI/本地故障注入用）。
- `scripts/test_distributed_cluster.sh`（新）：`docker compose -f docker-compose.yml -f docker-compose.ci.yml up -d --build` → 等三节点 `/health/readiness` + gateway 1883 就绪 → `make -C $GARDENER_DIR cluster-run-compose BROKER=mqtt://127.0.0.1:1883 ...` → 失败时 `docker compose logs` 落 `logs/` → `down --remove-orphans`。
- `Makefile`：新增
  ```make
  test-distributed:
    bash ./scripts/test_distributed_cluster.sh
  ```
  并把 `beta-check` 改为 `ci test-beta-assets test-integration-scylla test-distributed`。
- `docs/07-testing.md`：把 Docker Compose cluster 行从“smoke”升级为“故障注入验收”，补 `make test-distributed` 说明与场景矩阵。

CI：

- `.github/workflows/beta-check.yml`：在现有 job 后追加 distributed 步骤（ubuntu-latest 自带 docker compose），或拆独立 `distributed` job（`needs: beta-check`）。`make beta-check` 已含 `test-distributed` 即自动覆盖；如担心耗时，给 distributed 单独 job + 超时与 `docker compose logs` 工件上传。

### 2.4 覆盖场景与验收标准

| 场景 | 注入 | 通过判据 |
| --- | --- | --- |
| leader kill | 探测 raft leader → `docker compose kill` 该节点 | 新 leader 选出；gateway 上 publish/subscribe 在 N 秒内恢复；无消息丢失（QoS1/2 计数对账） |
| 节点 kill（非 leader） | kill 一个 follower | 集群继续服务；该节点恢复后重新 join |
| 恢复/rejoin | kill 后 `start` | 节点 readiness 恢复，承载新流量 |
| 同 ClientID 快速重连 | 在 node A 连接，kill/迁移后在 node B 用同 ClientID 快速重连，旧 owner 延迟 CloseClient | 新 owner 持续收消息，旧 owner 的 close 不踢掉新连接（owner-token fencing） |
| shared rollback | shared group consumer processing 中 kill 其所在节点 | processing 任务回滚→重新分配/重投，无永久 pending、无重复确认 |

整体验收：`make test-distributed` 本地与 `beta-check.yml` 上均稳定通过（连续 3 次无 flaky）；失败时自动产出 `docker compose logs` 工件。

---

## 3. (b) Scylla E2E 确认非 skip 并进 beta 门禁

### 3.1 现状

`TestScyllaBackedDeliveryStoreEndToEnd`（`integration,scylla` tag）在 `SKYTREE_SCYLLA_INTEGRATION!=1` 时 `t.Skip`。`scripts/test_scylla_integration.sh` 会起 docker-compose 的 `scylla`/`scylla-init` 并设 `SKYTREE_SCYLLA_INTEGRATION=1`，`make test-integration-scylla` 已在 `make beta-check` 内。覆盖 payload/task/cursor/dedupe/shared rollback（`RollbackSharedSubscriptionTask`）。缺口是“无法证明它在 CI 里真的跑了而不是被 skip”。

### 3.2 改动清单与验收

- `scripts/test_scylla_integration.sh`：`go test` 增加 `-run TestScyllaBackedDeliveryStoreEndToEnd -v -count=1`，并在脚本末尾解析输出，断言出现 `--- PASS: TestScyllaBackedDeliveryStoreEndToEnd` 且**未**出现 `--- SKIP`；否则 `exit 1`。这样“被 skip”在 CI 中等同失败。
- `.github/workflows/beta-check.yml`：确认 `make beta-check`（已含 `test-integration-scylla`）在 CI 跑通；上传 scylla `docker compose logs` 便于诊断。
- `docs/07-testing.md` / production-readiness：标注 Scylla E2E 为 beta 硬门禁且“非 skip 受 CI 断言保护”。

验收标准：beta-check CI 日志中该用例出现 `PASS`，注入 `SKYTREE_SCYLLA_INTEGRATION` 缺失的反向实验会让脚本失败（证明断言生效）。

---

## 4. (c) WAL 故障注入回归

### 4.1 现状

`internal/localstate/walsm/engine_test.go` 已有：`TestEngineSkipsFailedUncommittedEntryOnRestart`、`TestEngineCommitSaveFailureDoesNotApplyUpdate`，随 `go test ./...` 运行。但 `make test-race-core` 不含该包，且无显式“WAL 回归”门禁，缺“commit 持久化成功后 `Update` 失败 → 引擎须判失败、调用方不得在同引擎重试”的用例（`docs/07-testing.md` 已声明此语义）。

### 4.2 改动清单与验收

- `internal/localstate/walsm/engine_test.go`：新增 `TestEngineUpdateFailureAfterDurableCommitMarksEngineFailed`——commit WAL 已落盘后让 `Update` 返回错误，断言：`Write` 返回该错误；引擎进入 failed 状态；后续 `Write` 拒绝（不得 silently 重试）；重启 replay 会应用该已提交 entry（持久语义不丢）。
- `skyTree/Makefile`：新增
  ```make
  test-wal-fault:
    go test -race -count=1 ./internal/localstate/walsm/...
  ```
  并把 `test-race-core` 或 `ci` 显式纳入 `test-wal-fault`（推荐加进 `ci` 链路，保证每次 PR 都跑）。
- `docs/07-testing.md`：把第 4 节的 WAL 要求与新 target 对齐。

验收标准：`make test-wal-fault` 通过且包含 3 个故障注入用例；`make ci` 显式覆盖 walsm；人为让 commit-after-update 用例失败可复现红灯。

---

## 5. (d) 第三方 interop 从可选 smoke 提升为 release 门禁

### 5.1 现状

`scripts/mqtt5_interop_smoke.sh` 默认 `SKYTREE_MQTT5_INTEROP!=1` 即 `exit 0`（静默跳过）；需要 `mosquitto_pub`/`mosquitto_sub`（Paho 可选，`SKYTREE_MQTT5_PAHO_SMOKE_CMD`）。`make test-mqtt5-interop` 在 `ci` 与 `release.yml` 中都没有。`release.yml` 的 `release` job 仅 `needs: ci`，而 `ci` = 不含 interop。

### 5.2 改动清单与验收

- `.github/workflows/release.yml`：新增 `interop` job：
  1. `apt-get install -y mosquitto-clients`（Paho 用 `pip install paho-mqtt` + 仓库内 smoke 脚本，设 `SKYTREE_MQTT5_PAHO_SMOKE_CMD`）；
  2. `docker compose -f deploy/docker/docker-compose.yml up -d --build` 起集群（或起单节点 broker）；等 gateway `1883` 就绪；
  3. `SKYTREE_MQTT5_INTEROP=1 SKYTREE_MQTT_HOST=127.0.0.1 SKYTREE_MQTT_PORT=1883 make test-mqtt5-interop`；
  4. 失败上传 `docker compose logs`；结束 `down`。
  把 `release` job 改为 `needs: [ci, interop]`，使 interop 成为发布硬门禁。
- `scripts/mqtt5_interop_smoke.sh`：保留 env 开关用于本地，但在 CI 中通过显式设置 `SKYTREE_MQTT5_INTEROP=1` 强制运行；可加 `SKYTREE_MQTT5_INTEROP_REQUIRED=1` 模式，使“缺少 mosquitto/Paho 命令”从 warning 变为 `exit 1`（防止门禁形同虚设）。
- `docs/07-testing.md` / compliance-matrix：把 interop 从“optional smoke”更新为“release 门禁”。

验收标准：release 工作流在 Mosquitto（必跑）+ Paho（必跑）下通过；任一 interop 失败阻断发布；缺客户端工具时 CI 红灯而非绿灯跳过。

---

## 6. 逐项验收检查单（合并）

- [ ] (a) `make test-distributed` 存在并在 `beta-check.yml` 跑通，覆盖 leader kill / 节点 kill / 恢复 / 同 ClientID 快速重连 / shared rollback；全程 docker-compose，无 kubectl。
- [ ] (a) gardener `composeController` 有 fake-runner 单测；旧 `k8s-*` 场景移出默认 beta tag。
- [ ] (b) Scylla E2E 在 beta CI 日志中显示 `PASS` 且脚本对 `SKIP` 断言失败。
- [ ] (c) walsm 三个故障注入用例齐全，`make test-wal-fault` 进入 `ci`。
- [ ] (d) `release.yml` 的 `release` job `needs: [ci, interop]`，Mosquitto+Paho 必跑。
- [ ] 文档：本计划、production-readiness、beta-checklist、compliance-matrix、config-matrix、07-testing 全部与真实 target/状态一致。

## 7. 风险与备注

- docker-compose 单节点端口 override 仅供 CI/故障注入，不进生产模板，避免暴露面扩大。
- distributed/interop job 会拉镜像、起 Scylla，单 job 时长可能数分钟级；建议独立 job + 超时 + 日志工件，必要时 `schedule` 夜跑而非每 PR。
- 故障注入需消息对账（QoS1/2 计数、dedupe）判“无丢失/无重复确认”，避免“恢复即通过”的弱断言。
- 历史审计文档（`2026-05-19-*`）中的 `make test-short` 是当时的运行记录，作为历史快照保留，不改写。
