# client/internal 目录说明

## 目录职责
- 存放 `client` 包内部复用的小型基础组件。
- 这些实现不直接对外暴露，服务于协议细节处理。

## 设计目的
- 将 MQTT 协议处理中可复用但不应成为 broker 公共 API 的能力收敛到 internal 子包。
- 保持 `client` 主包只暴露必要桥接类型，避免其他 broker 包直接依赖协议细节工具。

## 子目录
- `disconnect/`：服务端 DISCONNECT 构造器。
- `packetid/`：Packet ID 生成与映射。
- `topicalias/`：MQTT5 Topic Alias 双向管理。

## 边界与注意事项
- internal 子包只服务 `client` 包及其子树，外部包不应绕过 `client` 的公开桥接能力直接使用。
- 新增协议小工具优先放在这里，只有确实需要跨包复用时再考虑提升到 pkg 层。
