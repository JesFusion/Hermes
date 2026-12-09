#!/usr/bin/env bash
set -euo pipefail

# Order matters below: redis before api/worker (they depend on it), base manifests
# before the monitoring stack (prometheus-adapter needs hermes_queue_depth to already
# be scraped), and Elasticsearch before Kibana/Filebeat (both point at it).
KUBECONFIG="${KUBECONFIG:?Set KUBECONFIG to the cluster kubeconfig path first}"
export KUBECONFIG

echo "==> applying base application manifests (namespace, config, redis, api, worker, hpa, ingress)"
kubectl apply -k k8s/base

echo "==> waiting for redis to become ready before api/worker depend on it"
kubectl -n hermes rollout status deployment/redis --timeout=120s

echo "==> waiting for api and worker rollouts"
kubectl -n hermes rollout status deployment/hermes-api --timeout=120s
kubectl -n hermes rollout status deployment/hermes-worker --timeout=120s

echo "==> installing kube-prometheus-stack (Prometheus + Grafana)"
helm upgrade --install kube-prometheus-stack prometheus-community/kube-prometheus-stack \
  -n monitoring --create-namespace \
  -f k8s/monitoring/prometheus-values.yaml

echo "==> installing prometheus-adapter (exposes hermes_queue_depth to the HPA)"
helm upgrade --install prometheus-adapter prometheus-community/prometheus-adapter \
  -n monitoring \
  -f k8s/monitoring/prometheus-adapter.yaml \
  --set prometheus.url=http://kube-prometheus-stack-prometheus.monitoring.svc

echo "==> creating the Grafana dashboard ConfigMap (auto-imported by the sidecar)"
kubectl -n monitoring create configmap hermes-dashboard \
  --from-file=k8s/monitoring/grafana-dashboard.json \
  --dry-run=client -o yaml | kubectl label -f - grafana_dashboard=1 --local -o yaml | kubectl apply -f -

echo "==> installing Elasticsearch"
helm upgrade --install elasticsearch elastic/elasticsearch -n monitoring -f k8s/monitoring/elk-values.yaml

echo "==> installing Kibana (chart defaults, pointed at the Elasticsearch release above)"
helm upgrade --install kibana elastic/kibana -n monitoring \
  --set elasticsearchHosts=http://elasticsearch-master.monitoring.svc:9200

echo "==> applying Filebeat (ships container logs to Elasticsearch)"
kubectl apply -f k8s/monitoring/filebeat-daemonset.yaml

echo "==> deploy complete"
