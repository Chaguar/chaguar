<!-- SPDX-License-Identifier: Apache-2.0 -->
# Sizing Profiles

This page gives a starting deployment for six load levels: what to deploy, how much CPU, memory,
disk and network each component needs, which settings to change from their defaults, and the latency
to expect. It covers the ordering service (router, batcher, consenter, assembler) and the committer
(sidecar, coordinator, verifier, validator-committer, query service, database).

The numbers are estimates. They come from load tests on one machine type with one workload, described
in [How these numbers were measured](#how-these-numbers-were-measured). Use them to plan a first
deployment, then confirm them with your own load test.

## Summary

| Profile | Load | Checked at | Latency, p50 / p99 | Ordering service | Committer database |
|---|---|---|---|---|---|
| Starter | 100 tx/s | 200 tx/s | 40-60 ms / 50-75 ms | 4 parties, 1 shard | PostgreSQL with a standby, or YugabyteDB |
| Low | 1,000 tx/s | 2,000 tx/s | 40-80 ms / 60-140 ms | 4 parties, 1 shard | PostgreSQL with a standby, or YugabyteDB |
| Medium | 10,000 tx/s | 20,000 tx/s | 55-85 ms / 70-115 ms | 4 parties, 1 shard | PostgreSQL with a standby, or YugabyteDB |
| High | 50,000 tx/s | 75,000 tx/s | 105-135 ms / 130-160 ms | 4 parties, 2 shards | YugabyteDB, 3 nodes |
| Very high | 100,000 tx/s | 250,000 tx/s | 113-116 ms / 197 ms | 4 parties, 4 shards | YugabyteDB, 12 tablet servers |
| Ultra high | 500,000 tx/s | - | 450 ms / 660 ms | 4 parties, 4 shards | YugabyteDB, 12 tablet servers |

Latency is end to end: from the client submitting a transaction to the committer reporting its status.
"Checked at" is the headroom rate each profile was also tested at, with the same resources.

The profiles differ from the defaults mainly in the ordering service's batching timers. The defaults
wait up to half a second to fill a batch, so at 100 tx/s every transaction waits about that long. With
the timers in [Configuration](#configuration), the same deployment answers in about 50 ms.

## Configuration

This section covers Starter to High. For Very high and Ultra high, see
[Very high and Ultra high](#very-high-and-ultra-high-deployment-and-settings).

### Ordering service

These are set in the ordering service's shared configuration, before the network starts: a change
needs a new configuration block.

| Setting | Default | Starter to Medium | High | Why |
|---|---|---|---|---|
| `Batching.BatchTimeouts.BatchCreationTimeout` | 500ms | 10ms | 20ms | How long a batcher waits to fill a batch. At low load no batch fills, so this is added to every transaction. |
| `Consensus.SmartBFT.RequestBatchMaxInterval` | 500ms (the sample configuration has 200ms) | 5ms | 10ms | How long the consenters wait to fill a proposal. The same effect, one stage later. |
| `Batching.BatchSize.MaxMessageCount` | 10,000 | 2,500 | 2,500 | The largest batch. At these timers batches rarely reach it below 50,000 tx/s; it bounds the work per batch above that. |

Everything else was left at its default, including `RequestBatchMaxCount` (100).

- **Lower timers cost CPU.** At 50,000 tx/s a batcher used 5-10 cores with 10 ms / 5 ms, against 5.3
  at the defaults. Below 20,000 tx/s the cost is small.
- **High uses 20 ms / 10 ms.** It held 50,000 and 75,000 tx/s. 10 ms / 5 ms saves about 30 ms at
  the median at 50,000 tx/s; if you use it at this load, confirm it in your load test.
- **Shorter timers also grow the consenter's ledger faster.** It grows per consensus decision, not per
  transaction: about 5 GB a day at 100 tx/s with 10 ms / 5 ms, against 0.45 GB at the defaults. Measure it on
  your deployment before sizing that disk.
- **Do not go below 10 ms / 5 ms.** Going there from 20 ms / 10 ms saved only about 5 ms at the
  median at 100 tx/s, so lower timers buy little for their CPU.

### Committer

The settings below cover Starter to High. Each row gives the value the measurements used and the
committer's built-in default. The Ansible collection already sets the two verifier values.

| Service | Setting | Value used | Built-in default | Note |
|---|---|---|---|---|
| Verifier | `parallel-executor.batch-time-cutoff` | 2ms | 500ms | At the built-in default a transaction can wait up to half a second at low load. |
| Verifier | `parallel-executor.batch-size-cutoff` | 500 | 50 | |
| Validator-committer | `resource-limits.min-transaction-batch-size` | 1 | 1 | Commit what has arrived rather than wait for more. |
| Query service | `min-batch-keys`, `max-batch-wait` | 1,024 keys, 100ms | the same | Not measured here. At low load a single-key read can wait the full `max-batch-wait`; lower it to the read latency you need. See the [performance tuning guide](../committer/docs/performance-tuning.md). |

## Resources per component

This section covers Starter to High. For Very high and Ultra high, see
[Very high and Ultra high](#very-high-and-ultra-high-deployment-and-settings).

Each cell gives two numbers, a **request** and a **limit**. CPU is in cores, memory in MiB or GiB.

- **Request: what to reserve.** It is what the component used at the profile's load. Kubernetes
  places a container only on a node with this much free, and keeps it for that container. On
  virtual machines, add up the requests of everything on a machine: that is the least the machine
  must have.
- **Limit: the most the component may take.** It covers bursts and the headroom rate: the profiles
  held their "Checked at" rate under these limits without a rise in latency. Going past a limit has
  a different effect for each resource:
  - **CPU past its limit is throttled.** The component slows down, and latency rises. Nothing fails.
    A tight CPU limit therefore shows up as a worse p99 first.
  - **Memory past its limit gets the container killed.** The component stops until it is restarted.
    That is why the memory limits sit well above the steady state, and why every component needs a
    restart policy.

In Kubernetes, set them as the container's `resources.requests` and `resources.limits`. For example,
one ordering-service party at the Medium profile reserves 6.5 cores and 1 GiB (2 + 3 + 1 + 0.5 cores,
4 × 256 MiB), and may burst to 18 cores and 7 GiB. Keep the sum of the limits on a node within what
the node has, or the components will compete for it during a burst.

The verifier's CPU scales with the signature scheme: these numbers are for one ECDSA signature a
transaction.

### Ordering service, per party

Each party runs one router, one consenter and one assembler, and one batcher per shard.

| Component | Starter, CPU cores | Low, CPU cores | Medium, CPU cores | High, CPU cores | Memory, every profile |
|---|---|---|---|---|---|
| Router | 0.25 / 1 | 0.5 / 2 | 2 / 7.5 | 16 / 20.5 | 256 MiB / 2 GiB |
| Batcher | 0.5 / 1 | 0.75 / 2 | 3 / 6.5 | 6.5 / 35 | 256 MiB / 1 GiB |
| Consenter | 0.5 / 1 | 0.5 / 2 | 1 / 3 | 2 / 4.5 | 256 MiB / 2 GiB |
| Assembler | 0.25 / 0.5 | 0.25 / 0.5 | 0.5 / 1 | 1 / 3.5 | 256 MiB / 2 GiB |

Starter to Medium run one shard, so one batcher per party. High runs two shards, two batchers per
party; its batcher row is per batcher. It was measured with one shard carrying the whole load, so
with two each batcher has headroom; confirm the two-shard latency with a load test. The batcher's
1 GiB memory limit is the value tested, see below. Every component's resident memory stayed under 300 MiB in steady state.

**Give every batcher a memory limit, or lower the host's write-back thresholds.** Without either,
a batcher can stall while the kernel flushes the ledger pages it has written, and the shard falls
behind. By default a host lets unwritten pages build up to 20% of its memory before it flushes them.
Either of these fixed it, holding 75,000 tx/s in every test:

- a 1 GiB memory limit on each batcher container: it bounds that container's unwritten pages, and
  the batcher itself stayed under 300 MiB;
- on hosts without container limits, `vm.dirty_background_bytes=67108864` and
  `vm.dirty_bytes=268435456` (64 MiB and 256 MiB).

### Committer

| Component | Starter, CPU cores | Low, CPU cores | Medium, CPU cores | High, CPU cores | Memory, every profile |
|---|---|---|---|---|---|
| Sidecar | 0.25 / 0.5 | 0.25 / 0.5 | 0.5 / 2 | 1.75 / 6 | 512 MiB / 2 GiB |
| Coordinator | 0.25 / 0.5 | 0.25 / 0.5 | 0.5 / 1.5 | 2 / 6.5 | 512 MiB / 2 GiB |
| Verifier | 0.25 / 0.5 | 0.5 / 1.5 | 2.5 / 9.5 | 11 / 35.5 | 512 MiB / 2 GiB |
| Validator-committer | 0.25 / 0.5 | 0.25 / 0.5 | 0.5 / 2 | 2 / 6 | 512 MiB / 2 GiB |
| Query service | 0.25 / 0.5 | 0.25 / 0.5 | 0.25 / 0.5 | 0.25 / 0.5 | 512 MiB / 2 GiB |

One instance of each.

**Set memory limits well above the steady state, and give every component a restart policy.** In
steady state these services use under 600 MiB, but a sudden rise in load briefly queues work in the
coordinator and the sidecar. A 512 MiB limit got the coordinator killed when the load jumped from
zero to 50,000 tx/s. Use 2 GiB or more.

### Database

| Component | Starter, CPU cores | Low, CPU cores | Medium, CPU cores | High, CPU cores | Memory |
|---|---|---|---|---|---|
| PostgreSQL primary (and the standby) | 0.25 / none | 0.25 / none | 0.5 / none | not tested | 8 GB shared buffers, no limit |
| YugabyteDB tablet server | 0.5 / 0.5 | 0.5 / 3 | 3 / 12 | 11 / 37 | limit 4 GiB at Starter and Low, 7.75 GiB at Medium, 33 GiB at High; grows with the data (below) |
| YugabyteDB master | 0.25 / 0.5 | 0.25 / 0.5 | 0.25 / 0.5 | 0.25 / 0.5 | limit 1 GiB |

Three tablet servers and three masters. PostgreSQL ran without limits, so its CPU is the
request only (it used 0.33 cores at 5,000 tx/s).

**Give tablet servers CPU limits well above their average.** A CPU limit throttles bursts that an
average hides. Tablet servers averaged 0.45 cores at 1,000 tx/s, yet a 1.5-core limit raised the p99
at 2,000 tx/s from about 95 ms to 236 ms; 3 cores brought it back to 138 ms.

**Database memory follows the data, not the rate.** A tablet server's resident memory grew with its
table: on one deployment taken up step by step, 2.5 GiB by the end of the 10,000 tx/s step and
26 GiB by the end of the 75,000 tx/s step. Size it from
the number of keys you will hold. Give each tablet server at least 4 GiB. PostgreSQL ran with 8 GB of
shared buffers.

## Choosing the database

**PostgreSQL with one synchronous standby suits Starter, Low and Medium.** One PostgreSQL node held
20,000 tx/s using under half a core, at lower latency than three YugabyteDB nodes on the same hardware:

| Load | PostgreSQL, one node | PostgreSQL, synchronous standby | YugabyteDB, 3 nodes |
|---|---|---|---|
| 100 tx/s | 38 / 52 ms | 38 / 54 ms | 45-49 / 60-66 ms |
| 1,000 tx/s | 46 / 65 ms | 44 / 72 ms | 64-76 / 87-107 ms |
| 2,000 tx/s | 43 / 62 ms | 42 / 70 ms | 60-73 / 94-138 ms |
| 10,000 tx/s | 58 / 72 ms | not tested | 70-82 / 87-109 ms |

p50 / p99. The standby was one network hop away and acknowledged every commit
(`synchronous_standby_names`), at no cost to the median.

There are three ways to run it, and they differ mostly in who handles failure:

| Option | Survives losing a database node | Who runs failover, backups and upgrades | Fits |
|---|---|---|---|
| Managed PostgreSQL service, high-availability tier | Yes: the provider keeps a standby, usually in another zone, and fails over to it | The provider | Starter to Medium, when you do not want to operate a database |
| Self-run PostgreSQL with a synchronous standby | Yes, once something promotes the standby | You, with a failover tool such as Patroni or a Kubernetes operator | Starter to Medium, on your own hardware |
| YugabyteDB, 3 or more nodes | Yes: the remaining nodes elect new leaders on their own | You | Any profile; the only option tested from High up |

- **A managed service is the simplest choice for the lower profiles.** It gives replication,
  automatic failover, backups and point-in-time recovery without running anything yourself. The
  committer needs only tables and PL/pgSQL functions: no extensions and no superuser, so the
  standard tiers work.
- **Place it close to the validator-committer.** The latency rule below applies to a managed
  service as much as to your own. Pick the same region, and the zone of its primary if the provider
  lets you.
- **A standby in another zone adds its round trip to each commit.** A synchronous standby
  acknowledges every commit, so the commit waits for it. The tests above had the standby on the next
  machine; a cross-zone standby was not measured. It costs less than distance to the
  validator-committer, which makes several round trips per block, but check it in your load test.
- **A failover pauses commits.** While the database fails over, the committer cannot commit; managed
  services typically take seconds to a minute or two. Test a failover in your deployment.
- **Keep the validator-committer within about 1 ms of the database.** It makes several round trips
  per block. Each millisecond added between them cost 4-6 ms of median latency: at 2,000 tx/s, 42 ms
  with no delay, 49 ms at 1 ms, 54 ms at 2 ms.
- **Use YugabyteDB for High and above.** One PostgreSQL primary was not tested past 20,000 tx/s, and
  the High and Ultra high profiles were measured with YugabyteDB only.

## Storage

Each copy of the ledger grows with every transaction. Measured growth, per transaction:

| What | Copies | 262-byte transaction | About 1 KB transaction |
|---|---|---|---|
| Batcher ledger | every party, every shard | 355 B | 1,140 B |
| Assembler ledger | every party | 355 B | 1,140 B |
| Sidecar ledger, with the transaction-ID index | every committer | 455-465 B | 1,240-1,280 B |
| YugabyteDB, each node | replication factor | 585-645 B | 2,200-2,300 B |

In gigabytes a day for each 100 tx/s: multiply bytes per transaction by 8.64. So at 100 tx/s and
1 KB, each batcher and assembler ledger grows about 9.8 GB a day, and each sidecar ledger about 11 GB.
With four parties and one shard that is eight orderer copies and one sidecar copy, about 90 GB a day
in all, before the database. There is no pruning yet; plan for the ledger to keep growing.

- **The database figure is before compaction.** YugabyteDB stores data in an LSM tree that is
  compacted later, so its size on disk moves around this figure.
- **Writes are larger than growth.** At 75,000 tx/s the sidecar wrote 212 MB/s for 34 MB/s of growth
  (the transaction-ID index's compaction), and each tablet server wrote about 260 MB/s for 42 MB/s of
  growth. Size the disk's write bandwidth from the write rate, not from growth.
- **The consenter** grows per consensus decision; see [Configuration](#ordering-service).

All tests used local NVMe disks. A network volume adds latency to every write the database and the
ledgers make.

## Network

The traffic a party's machine sent and received, per transaction, measured at 20,000 tx/s:

| | 262-byte transaction | About 1 KB transaction |
|---|---|---|
| Into each party | 410-750 B | 1,190-2,300 B |
| Out of the busiest party | 1,100 B | 4,530 B |

About three times the transaction size in and four and a half times out. The busiest party is the one
whose batcher distributes the shard's batches to the others. At 75,000 tx/s and 1 KB that is about
340 MB/s, or 2.7 Gb/s, out of one party. The committer's sidecar receives each block once from one
assembler.

## Very high and Ultra high: deployment and settings

Both were measured on one earlier fleet of a different machine type, with whole machines rather than
per-component limits. They share the deployment and the settings below and differ only in the batch
size: Ultra high cuts batches of 10,000 transactions, Very high of 500.

### Ultra high, about 500,000 tx/s

It reached 499,000 tx/s at a 447 ms median and a 658 ms p99. The database is the tier to grow first:
it was the busiest, at 83% CPU and 88% disk busy. Use 10,000-transaction batches: consensus orders
about 560 batches a second, so 500-transaction batches stop near 280,000 tx/s.

| Tier | Machines | Each machine | What runs |
|---|---|---|---|
| Ordering service | 28: 7 per party | See the next table | Per party: a router, a consenter, an assembler and four batchers (one per shard), each on a machine of its own. Four parties, four shards. |
| Committer | 17 | 64 vCPUs, 160 GiB, two local SSDs of 1,040 GB | The sidecar, the coordinator and three verifiers, each on a machine of its own. Twelve database machines, each running a tablet server on both disks; six of them also run a validator-committer, and three run a master. |
| Outside the network | 2 | | The load generator, and the monitoring and certificate authority. |

The ordering service's machines per party:

| Component | Machines per party | Each machine | Storage | Ledger growth, Ultra high | Ledger growth, Very high |
|---|---|---|---|---|---|
| Router | 1 | 64 vCPUs, 80 GiB | Small; need not be SSD | none | none |
| Batcher | 4, one per shard | 32 vCPUs, 80 GiB | SSD, large | 44 MB/s, 3.8 TB a day each | 8.9 MB/s, 0.77 TB a day each |
| Consenter | 1 | 32 vCPUs, 80 GiB | SSD, medium | per consensus decision | per consensus decision |
| Assembler | 1 | 32 vCPUs, 80 GiB | SSD, large | 178 MB/s, 15 TB a day | 36 MB/s, 3.1 TB a day |

The router verifies every transaction's signature, so it needs the cores. The growth figures are
for 262-byte transactions (see [Storage](#storage)); scale them with your transaction size. The
measured deployment put two batchers on each machine, on 20 machines in all; one batcher per machine
removes that sharing.

The sidecar's ledger uses one disk.
Each tablet server gets both disks as separate data directories (`--fs_data_dirs`), not a stripe.

**Ordering settings** that differ from the defaults:

| Setting | Value | Default |
|---|---|---|
| `General.Cluster.SendBufferSize` | 10,000 | 100 |
| `Consensus.SmartBFT.RequestBatchMaxInterval` | 50ms | 500ms (the sample configuration has 200ms) |
| `Consensus.SmartBFT.IncomingMessageBufferSize` | 200 | 10,000 |
| `Consensus.SmartBFT.RequestPoolSize` | 400 | 50,000 |

`Batching.BatchSize.MaxMessageCount` is 10,000 (the default) for Ultra high and 500 for Very high.
`BatchCreationTimeout` stays at 500ms; at these rates batches fill long before the timer. Four shards
are enough: eight reached the same rate with a higher p99.

**Committer and database settings** that differ from the defaults:

| Service | Setting | Value | Default |
|---|---|---|---|
| Sidecar | `ledger.disable-tx-id-index` | true | false |
| Sidecar | `ledger.sync-interval` | 100 blocks | every block |
| Sidecar | `channel-buffer-size` | 5 | 100 |
| Sidecar | `waiting-txs-limit` | 500,000 | 100,000 |
| Sidecar | `max-workers-for-tx-parsing` | 16 | 1 |
| Sidecar | `notification.max-timeout` | 10min | 1min |
| Sidecar | `server.max-concurrent-streams` | unlimited | 10 |
| Sidecar | `server.rate-limit` | off | 5,000/s |
| Coordinator | `dependency-graph.use-simple-manager` | true | false |
| Coordinator | `num-of-local-dep-constructors` | 4 | 1 |
| Coordinator | `dependency-graph.waiting-txs-limit` | 500,000 | 100,000 |
| Verifier | `parallel-executor.parallelism` | 128 | 4 |
| Verifier | `parallel-executor.batch-size-cutoff` | 500 | 50 |
| Verifier | `parallel-executor.batch-time-cutoff` | 2ms | 500ms |
| Verifier | `parallel-executor.channel-buffer-size` | 1,000 | 50 |
| Validator-committer | `resource-limits.max-workers-for-preparer` | 16 | 1 |
| Validator-committer | `resource-limits.max-workers-for-validator` | 16 | 1 |
| Validator-committer | `resource-limits.max-workers-for-committer` | 64 | 20 |
| Validator-committer | `resource-limits.timeout-for-min-transaction-batch-size` | 2s | 5s |
| Validator-committer | `database.max-connections` | 128 | 20 |
| Validator-committer | `database.min-connections` | 16 | 1 |
| Validator-committer | `database.load-balance` | true | false |
| Validator-committer | `database.retry.max-interval` | 60s | 10s |
| Validator-committer | `database.retry.max-elapsed-time` | 15min | 10min |
| Validator-committer | `database.table-pre-split-tablets` | 120 | none |
| Every service | `flow-control.initial-window-size` | 16 MiB | 64 KiB |
| Every service | `flow-control.initial-conn-window-size` | 32 MiB | 64 KiB |
| Every service | `keep-alive.params.time` | 5min | 2h |
| Every service | `keep-alive.params.timeout` | 10min | 20s |
| Every service | `keep-alive.enforcement-policy.min-time` | 1min | 5min |
| YugabyteDB | `--ysql_max_connections` | 500 | 300 |

The [performance tuning guide](../committer/docs/performance-tuning.md)'s "A Starting Point for
Large Deployments" explains why each value was chosen. Three come with conditions:

- `ledger.disable-tx-id-index` only if no client needs `GetBlockByTxID` or `GetTxByID`, and only on
  an empty ledger.
- `use-simple-manager` only for workloads with few key conflicts; the test workload had none.
- `database.load-balance` needs every database node in every database certificate's SANs, or all
  connections stay on one node.

### Very high, about 100,000 tx/s

The Ultra high deployment and settings with `MaxMessageCount` at 500. The smaller batches fill sooner,
which cuts the latency to about a quarter of what 10,000-transaction batches give at the same rate.
Two runs, end to end, p50 / p99:

| Load | 500-transaction batches | 10,000-transaction batches |
|---|---|---|
| 100,000 tx/s | 113-116 / 197 ms | 428 / 693 ms |
| 150,000 tx/s | 131-135 / 200-214 ms | 357 / 545 ms |
| 200,000 tx/s | 125-131 / 220-232 ms | 319 / 483 ms |
| 250,000 tx/s | 152-158 / 280-286 ms | 311 / 460 ms |

At 100,000 tx/s the busiest machine, a router, was at 36% CPU, so fewer machines can likely carry
this load; confirm a smaller deployment with a load test. Keep at least two shards: one shard was
not shown to hold 100,000 tx/s.

## How these numbers were measured

- **Software:** the released committer 1.0.9 and orderer 1.0.13 in containers, deployed with the
  Ansible collection 0.13.0.
- **Machines:** 64 vCPUs (Intel Sapphire Rapids), 157 GiB of memory, two local NVMe disks, 25 Gb/s
  links. Seven machines: one party of the ordering service on each of four; the committer and three
  database nodes on the other three.
- **Workload:** each transaction reads and writes two keys of 32 bytes. Values were 32 bytes (a
  262-byte transaction) or 412 bytes (about 1 KB). One namespace, one ECDSA signature per
  transaction, no key conflicts between transactions.
- **Method:** each setting was a fresh deployment, with a 90-second warm-up and a 300-second
  measurement at each rate. Limits were applied as container CPU and memory caps, the same cgroup
  controls Kubernetes uses. CPU and memory are each container's own, from cAdvisor.
- **Not covered:** container networking overhead (CNI, overlays), network-attached storage, larger
  transactions, conflicting transactions and other signature schemes. A post-quantum signature
  scheme such as ML-DSA makes each transaction several kilobytes, which raises the network, storage
  and verifier figures in proportion.

Validate with your own workload before production. The
[performance tuning guide](../committer/docs/performance-tuning.md) explains each setting and how to
find the stage that limits your deployment.
