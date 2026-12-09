# Hermes: Distributed Job Dispatch & Autoscaling Platform

A self-hosted, Kubernetes-native job queue. Go API → Redis → Go worker pool, autoscaled on live queue depth (not CPU), observed via Prometheus/Grafana + ELK, provisioned by Terraform, deployed via GitHub Actions OIDC with zero static AWS credentials and zero open inbound ports for CI.

**Stack:** Go · Redis · Docker · Kubernetes (k3s) · Terraform · GitHub Actions · Prometheus · Grafana · ELK (Elasticsearch/Filebeat/Kibana) · AWS (EC2, ECR, IAM, VPC, SSM)

See [`ARCHITECTURE.md`](ARCHITECTURE.md) for the design doc and tradeoffs.

---

## Prerequisites

| Tool | Version | Why |
|---|---|---|
| Go | 1.22+ | Build/test the services |
| Docker | any recent | Build images, run `docker compose` locally |
| AWS CLI | v2 | Configured with a profile that has admin access to a throwaway AWS account |
| Terraform | 1.6+ | Provision infra |
| kubectl | 1.28+ | Talk to the k3s cluster |
| kustomize | 5.0+ | Patch image tags, apply manifests |
| helm | 3.x | Install the monitoring stack |
| An AWS EC2 key pair | N/A | Create one first: `aws ec2 create-key-pair --key-name hermes-dispatch --query 'KeyMaterial' --output text > ~/.ssh/hermes-dispatch.pem && chmod 400 ~/.ssh/hermes-dispatch.pem` |

Confirm your AWS CLI is pointed at the right account before doing anything else:

```
aws sts get-caller-identity
```

---

## Part 1: Local Execution Walkthrough

Fastest path to seeing this work, no AWS involved.

**1. Start everything:**
```
docker compose up --build
```
Expected output: three containers (`redis`, `api`, `worker`) logging startup lines, ending with `hermes-api listening on :8080` and `hermes-worker health/metrics listening on :9090`.

**2. Submit a job:**
```
curl -X POST localhost:8080/jobs -d '{"type":"webhook","payload":"https://example.com/hook"}'
```
Expected output:
```json
{"job_id":"a1b2c3...","idempotency_key":"9f8e7d..."}
```

**3. Watch it get processed:** in the `worker` container's logs within a second or two you'll see nothing (success is silent by design); confirm via metrics instead:
```
curl -s localhost:9090/metrics | grep hermes_jobs_completed_total
```
Expected output: `hermes_jobs_completed_total 1`

**4. Check health endpoints:**
```
curl localhost:8080/healthz   # -> ok
curl localhost:8080/readyz    # -> ready
```

**5. Run the test suite directly (outside Docker):**
```
go test ./... -v
```
Expected: 7 tests pass, including real round-trips against an in-process fake Redis server (see `test/queue_test.go` for why no real Redis is needed for unit tests).

---

## Part 2: AWS Deployment Walkthrough

**1. Create the Terraform remote state backend (one-time, before first `terraform init`):**
```
aws s3api create-bucket --bucket <your-unique-bucket-name> --region us-east-1
aws s3api put-bucket-versioning --bucket <your-unique-bucket-name> --versioning-configuration Status=Enabled
aws dynamodb create-table --table-name hermes-dispatch-tf-lock \
  --attribute-definitions AttributeName=LockID,AttributeType=S \
  --key-schema AttributeName=LockID,KeyType=HASH \
  --billing-mode PAY_PER_REQUEST
```
Edit `infra/backend.tf` and replace `REPLACE_WITH_YOUR_UNIQUE_BUCKET_NAME` with the bucket name you just created. Also replace the same placeholder in `infra/iam.tf`'s S3 statement.

**2. Find your current public IP (for the SSH security group rule):**
```
curl -s https://checkip.amazonaws.com
```

**3. Provision the infrastructure:**
```
cd infra
terraform init
terraform apply \
  -var="allowed_ssh_cidr=<your-ip>/32" \
  -var="key_pair_name=hermes-dispatch" \
  -var="github_org_repo=<your-github-username>/hermes-dispatch"
```
Expected output ends with Terraform's `Outputs:` block showing `k3s_server_public_ip`, `ecr_repository_url_api`, `ecr_repository_url_worker`, and `ci_role_arn`. **Save `ci_role_arn`**: you'll add it as a GitHub Actions secret next.

**4. Wire up GitHub Actions:**
In your GitHub repo settings → Secrets and variables → Actions, add a repository secret named `CI_ROLE_ARN` with the value from step 3.

**5. Pull a local kubeconfig (useful for manual `kubectl`/`helm`, even though CI deploys without one):**
```
cd ..
./scripts/bootstrap_kubeconfig.sh <k3s_server_public_ip> ~/.ssh/hermes-dispatch.pem
export KUBECONFIG=~/.kube/hermes-dispatch.yaml
kubectl get nodes
```
Expected output: 2 nodes, status `Ready`.

**6. First deploy:** either push to `main` and let `cd.yml` handle it, or run manually:
```
./scripts/deploy.sh
```
This applies the base app manifests in dependency order, then installs the monitoring stack (Prometheus, Grafana, prometheus-adapter, Elasticsearch, Kibana, Filebeat) via Helm. Expect this step to take several minutes; it's pulling several Helm charts' worth of images onto two small nodes.

**7. Verify the deployment:**
```
kubectl -n hermes get pods
kubectl -n monitoring get pods
```
All pods should reach `Running` / `1/1 Ready` within a few minutes.

**8. Hit the live API:**
```
curl -X POST http://<k3s_server_public_ip>/jobs -d '{"type":"resize","payload":"image-001.jpg"}'
```

**9. View dashboards (port-forward, since Grafana has no public Ingress by default):**
```
kubectl -n monitoring port-forward svc/kube-prometheus-stack-grafana 3000:80
```
Open `http://localhost:3000` (default user `admin`, password set in `k8s/monitoring/prometheus-values.yaml`). The "Hermes: Job Dispatch Platform" dashboard is pre-provisioned.

**10. Trigger chaos (optional, but this is the whole point):**
```
pip install boto3
python3 ops/chaos_monkey.py --region us-east-1
```
Watch the Grafana dashboard's "Worker Replica Count" and "Queue Depth" panels while submitting a burst of jobs, then run the chaos script and watch recovery happen live.

---

## Part 3: AWS Teardown Runbook (MANDATORY, run this when you're done)

Run these **in order**. Skipping steps or running them out of order is how a "finished" demo project quietly costs money for months.

**1. Delete the Kubernetes-level resources first** (so their EBS-backed PVCs get released before Terraform tries to tear down the nodes underneath them):
```
export KUBECONFIG=~/.kube/hermes-dispatch.yaml
helm uninstall elasticsearch kibana -n monitoring
helm uninstall prometheus-adapter kube-prometheus-stack -n monitoring
kubectl delete -f k8s/monitoring/filebeat-daemonset.yaml
kubectl delete -k k8s/base
```

**2. Empty both ECR repositories** (Terraform's `force_delete = true` will remove them even with images inside, but emptying first makes destroy faster and lets you confirm nothing unexpected is in there):
```
aws ecr list-images --repository-name hermes-dispatch-api --query 'imageIds[*]' --output json > /tmp/api-images.json
aws ecr batch-delete-image --repository-name hermes-dispatch-api --image-ids file:///tmp/api-images.json || true
aws ecr list-images --repository-name hermes-dispatch-worker --query 'imageIds[*]' --output json > /tmp/worker-images.json
aws ecr batch-delete-image --repository-name hermes-dispatch-worker --image-ids file:///tmp/worker-images.json || true
```

**3. Destroy all Terraform-managed infrastructure** (VPC, EC2 nodes, IAM roles/OIDC provider, security groups, ECR repos):
```
cd infra
terraform destroy \
  -var="allowed_ssh_cidr=<your-ip>/32" \
  -var="key_pair_name=hermes-dispatch" \
  -var="github_org_repo=<your-github-username>/hermes-dispatch"
cd ..
```
Expected output: `Destroy complete! Resources: N destroyed.`

**4. Independently verify nothing is left billing** (don't just trust step 3's exit code):
```
./scripts/teardown_check.sh
```
Expected output: `TEARDOWN VERIFIED: no lingering EC2/EBS/EIP/ECR resources for hermes-dispatch.` If it instead reports `TEARDOWN INCOMPLETE`, manually investigate and delete whatever it listed before moving on.

**5. Remove the Terraform state backend itself** (only once you're certain no other environment still depends on it):
```
aws s3 rm s3://<your-unique-bucket-name> --recursive
aws s3api delete-bucket --bucket <your-unique-bucket-name>
aws dynamodb delete-table --table-name hermes-dispatch-tf-lock
```

**6. Delete the EC2 key pair if you no longer need it:**
```
aws ec2 delete-key-pair --key-name hermes-dispatch
rm ~/.ssh/hermes-dispatch.pem
```

At this point your AWS bill for this project should read **$0 going forward.**
