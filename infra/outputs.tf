output "k3s_server_public_ip" {
  description = "Public IP of the k3s control-plane node, used by bootstrap_kubeconfig.sh."
  value       = aws_instance.server.public_ip
}

output "k3s_agent_public_ips" {
  description = "Public IPs of the k3s agent node(s), for SSH/debugging."
  value       = aws_instance.agent[*].public_ip
}

output "ecr_repository_url_api" {
  description = "Full ECR repository URI for the hermes-api image, consumed by cd.yml's docker push step."
  value       = aws_ecr_repository.api.repository_url
}

output "ecr_repository_url_worker" {
  description = "Full ECR repository URI for the hermes-worker image, consumed by cd.yml's docker push step."
  value       = aws_ecr_repository.worker.repository_url
}

output "ci_role_arn" {
  description = "IAM role ARN GitHub Actions assumes via OIDC; set this as the role-to-assume in cd.yml."
  value       = aws_iam_role.ci.arn
}
