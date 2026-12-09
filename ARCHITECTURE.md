# Hermes: Architecture

## What this is

Hermes is a distributed job dispatch platform: a Go HTTP API accepts work, a Redis list holds it, and a pool of Go worker pods drains it, with the worker pool's size controlled by a Kubernetes HorizontalPodAutoscaler reacting to live queue depth, not CPU.

## System diagram

```
                    ┌──────────────┐
  client ──HTTP────▶│   Traefik    │
                    │   Ingress    │
                    └──────┬───────┘
                           ▼
                    ┌──────────────┐        ┌───────────┐
                    │  hermes-api  │──push──▶│   Redis   │
                    │ (2 replicas) │         │  (1 pod,  │
                    └──────────────┘         │  AOF PVC) │
                                              └─────┬─────┘
                                                    │ BRPOPLPUSH
                                                    ▼
                                          ┌─────────────────────┐
                                          │   hermes-worker      │
                                          │  (HPA: 1 → 10 pods,  │
                                          │   scales on queue    │
                                          │   depth)             │
                                          └──────────┬───────────┘
                                                      │ /metrics
                                 ┌────────────────────▼───────────────────┐
                                 │ Prometheus → Prometheus Adapter → HPA   │
                                 │ Grafana (dashboards)                    │
                                 │ Filebeat → Elasticsearch → Kibana       │
                                 └──────────────────────────────────────────┘
```

## Core design decisions

**Queue-depth-driven autoscaling, not CPU-driven.** Workers spend almost all their time blocked on I/O (simulated downstream calls, Redis round-trips), so CPU usage stays flat near zero even under heavy backlog. The HPA instead reads an External metric, `hermes_queue_depth`, sourced from Prometheus via the Prometheus Adapter. This is the single most important architectural choice in the system: it's the difference between an autoscaler that reacts to the actual problem (a growing backlog) versus one that never fires because the symptom it's watching (CPU) never changes.

**The reliable-queue pattern (`BRPOPLPUSH`), not a plain `RPOP`.** A worker that crashed between popping a job and finishing it must not simply lose that job. `BRPOPLPUSH` atomically moves a job from the main list to a per-worker "processing" list: a job sitting there when a pod dies is still visible and recoverable, rather than vanishing into whatever that pod's memory held.

**A hand-rolled RESP client and Prometheus exposition format, not go-redis or client_golang.** This was a deliberate tradeoff, not an oversight; see `internal/queue/redis_queue.go` and `internal/metrics/metrics.go` for the full reasoning. Short version: it keeps `go.mod` free of external dependencies (this project builds and `go vet`s with zero network access to a module proxy), and it forces an honest, demonstrable understanding of what those libraries are actually doing on the wire. A real production team should still use the battle-tested libraries.

**Self-hosted k3s on two EC2 nodes, not EKS.** EKS's control-plane fee (~$0.10/hr) and the typical NAT Gateway cost (~$0.045/hr + data) would roughly 5-10x this project's running cost for capability this project doesn't need at this scale. k3s is a single binary that gives the full Deployment/Service/HPA/Ingress feature set for the cost of the two `t3.micro` nodes alone.

**Deployment via AWS Systems Manager Run Command, not an open port to the cluster.** The CI/CD pipeline never opens `6443` (the Kubernetes API) or `22` (SSH) to GitHub's dynamic runner IP ranges. Instead, the CI role is granted `ssm:SendCommand`, and the deploy step asks AWS to run a shell script *on* the server node, a connection the SSM agent itself initiates outbound. No inbound port is ever opened for CI to reach the cluster.

## Failure modes this system is designed to survive

| Failure | What happens | Why |
|---|---|---|
| A worker pod crashes mid-job | The job stays visible in the Redis "processing" list; nothing silently discards it. A human or a future reaper process can detect and act on orphaned processing-list entries. | `BRPOPLPUSH`'s atomic move pattern. |
| A job fails repeatedly | After `MaxAttempts` (default 5) with exponential backoff, it moves to a dead-letter "poison" list instead of retrying forever. | `internal/job`'s `Exhausted()`/`NextBackoff()`. |
| Redis is temporarily unreachable | `/readyz` fails, the pod is pulled from Service endpoints (no traffic routed to it), but the pod is NOT restarted; it recovers on its own once Redis is back. | Liveness and readiness are deliberately separate checks. |
| A rolling deploy or node drain | SIGTERM triggers a graceful shutdown: in-flight HTTP requests finish (api), in-flight jobs finish (worker) before the process exits. | Context cancellation + `sync.WaitGroup` in both `cmd/api` and `cmd/worker`. |
| An entire EC2 node disappears | k3s reschedules affected pods onto the surviving node within roughly 30-60s. Provable, not assumed: `ops/chaos_monkey.py` exists specifically to trigger this on demand. | Kubernetes' own node-failure detection and rescheduling. |

## Security model

- **No static AWS credentials anywhere.** GitHub Actions authenticates to AWS via OIDC (`infra/iam.tf`'s `aws_iam_openid_connect_provider`), receiving a short-lived, workflow-scoped token instead of a long-lived access key.
- **Two separate IAM roles with disjoint permissions.** The CI role can push images and run Terraform for this project's resources only. The EC2 node role can only *pull* images; it cannot push, and cannot touch IAM, S3, or Terraform state. A compromised node cannot compromise the supply chain.
- **The deploy path never opens an inbound port for automation.** See the SSM Run Command decision above.
- **Deliberately unauthenticated internal services.** Redis and Elasticsearch both run with no authentication, documented explicitly in `k8s/base/secrets.yaml.example` and `k8s/monitoring/elk-values.yaml` as acceptable *only* because neither has a Service exposed outside the cluster's internal network on a single-tenant cluster. This is flagged, not hidden, as the first thing to change before this pattern touches a multi-tenant environment.

## Tradeoffs made explicitly, not accidentally

- **One Redis pod, not a cluster.** A single point of failure for the queue itself, accepted because running Redis Cluster/Sentinel for a 2-node demo cluster would cost more complexity than the reliability it buys at this scale.
- **Two EC2 nodes, not three+.** A k3s server and one agent is the minimum that demonstrates "pods reschedule when a node dies" at all; adding a third node would improve realistic HA further but roughly 50% increase the baseline running cost for a demo that doesn't need it.
- **Simulated job processing, not real downstream integrations.** `processJob()` sleeps and randomly fails rather than actually calling a webhook or resizing an image; the point of this project is the dispatch/retry/autoscale/observability machinery, not any particular job payload.
