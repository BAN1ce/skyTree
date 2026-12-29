# Standalone QoS 1 measurements

Historical development runs, 2026-12-28. The broker and load generator each had a dedicated 2 vCPU, 4 GiB Linux VM in the same region. One broker, local WAL state, Badger queue and payload storage, no TLS or external database. Each MQTT 5 client published 256-byte messages to its own subscription at a target of one per second with one unacknowledged publish at a time.

| Clients | Sent | PUBACK | Unique deliveries | End-to-end p99 |
| ---: | ---: | ---: | ---: | ---: |
| 1,000 | 120,000 | 120,000 | 120,000 | 56.10 ms |
| 10,000, run 1 | 129,727 | 129,727 | 129,727 | 14.31 s |
| 10,000, run 2 | 130,540 | 130,540 | 130,540 | 14.95 s |

Counts include the drain period. No duplicates, misroutes or unexpected disconnects were observed in these completed runs. The 10,000-client tests sustained about 1,038 and 1,044 publishes/s across the 125-second send window, well below the 10,000/s target. Both reached 10,000 SUBACKs within 20 seconds. Connection count alone does not predict throughput.

万连接两轮均在 20 秒内完成订阅，发送窗口平均约每秒 1,038 和 1,044 条，未达到每秒一万条的目标。结果来自历史单机测试，不能用于推算集群、TLS 或混合部署容量。
