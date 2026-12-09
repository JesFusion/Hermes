#!/usr/bin/env bash
set -euo pipefail

SERVER_IP="${1:?Usage: bootstrap_kubeconfig.sh <k3s_server_public_ip> [ssh_key_path]}"
SSH_KEY="${2:-$HOME/.ssh/id_rsa}"
OUT_PATH="${KUBECONFIG_OUT:-$HOME/.kube/hermes-dispatch.yaml}"

mkdir -p "$(dirname "$OUT_PATH")"

ssh -i "$SSH_KEY" -o StrictHostKeyChecking=accept-new "ubuntu@${SERVER_IP}" \
  "sudo cat /etc/rancher/k3s/k3s.yaml" > "$OUT_PATH"

# k3s always writes 127.0.0.1 into its own kubeconfig since that IS the API server from
# the node's own point of view; without this substitution kubectl can't reach it remotely.
sed -i "s/127.0.0.1/${SERVER_IP}/" "$OUT_PATH"

echo "kubeconfig written to ${OUT_PATH}"
echo "run: export KUBECONFIG=${OUT_PATH}"
