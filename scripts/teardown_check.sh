#!/usr/bin/env bash
set -euo pipefail

# Queries the AWS API directly rather than Terraform state: a resource created outside
# Terraform (manually, or from a previous failed apply) wouldn't show up in state but
# still bills, so this is the actual source of truth for "is anything still running".
REGION="${AWS_REGION:-us-east-1}"
PROJECT_TAG="hermes-dispatch"
FOUND_LEFTOVERS=0

echo "==> checking for lingering EC2 instances tagged Project=${PROJECT_TAG}"
INSTANCES=$(aws ec2 describe-instances --region "$REGION" \
  --filters "Name=tag:Project,Values=${PROJECT_TAG}" "Name=instance-state-name,Values=pending,running,stopping,stopped" \
  --query "Reservations[].Instances[].InstanceId" --output text)
if [ -n "$INSTANCES" ]; then
  echo "FOUND lingering instances: $INSTANCES"
  FOUND_LEFTOVERS=1
fi

echo "==> checking for lingering EBS volumes tagged Project=${PROJECT_TAG}"
VOLUMES=$(aws ec2 describe-volumes --region "$REGION" \
  --filters "Name=tag:Project,Values=${PROJECT_TAG}" \
  --query "Volumes[].VolumeId" --output text)
if [ -n "$VOLUMES" ]; then
  echo "FOUND lingering EBS volumes: $VOLUMES"
  FOUND_LEFTOVERS=1
fi

echo "==> checking for lingering Elastic IPs tagged Project=${PROJECT_TAG}"
EIPS=$(aws ec2 describe-addresses --region "$REGION" \
  --filters "Name=tag:Project,Values=${PROJECT_TAG}" \
  --query "Addresses[].AllocationId" --output text)
if [ -n "$EIPS" ]; then
  echo "FOUND lingering Elastic IPs (these bill hourly when unattached!): $EIPS"
  FOUND_LEFTOVERS=1
fi

echo "==> checking for lingering ECR repositories for this project"
for repo in "${PROJECT_TAG}-api" "${PROJECT_TAG}-worker"; do
  if aws ecr describe-repositories --region "$REGION" --repository-names "$repo" >/dev/null 2>&1; then
    echo "FOUND lingering ECR repo: $repo"
    FOUND_LEFTOVERS=1
  fi
done

echo ""
echo "NOTE: the S3 state bucket and DynamoDB lock table (backend.tf) are NOT"
echo "checked or deleted by this script on purpose. Once you are certain no"
echo "other environment depends on them, remove them manually:"
echo "  aws s3 rm s3://REPLACE_WITH_YOUR_UNIQUE_BUCKET_NAME --recursive"
echo "  aws s3api delete-bucket --bucket REPLACE_WITH_YOUR_UNIQUE_BUCKET_NAME"
echo "  aws dynamodb delete-table --table-name hermes-dispatch-tf-lock"

if [ "$FOUND_LEFTOVERS" -eq 1 ]; then
  echo ""
  echo "TEARDOWN INCOMPLETE: lingering billable resources found above."
  exit 1
fi

echo ""
echo "TEARDOWN VERIFIED: no lingering EC2/EBS/EIP/ECR resources for ${PROJECT_TAG}."
