variable "project_name" {
  description = "Short name used in resource names and tags."
  type        = string
  default     = "hermes-dispatch"
}

variable "aws_region" {
  description = "AWS region every resource is created in."
  type        = string
  default     = "us-east-1"
}

variable "instance_type" {
  description = "EC2 instance type for both k3s nodes."
  type        = string
  default     = "t3.micro"
}

variable "node_count" {
  description = "Number of EC2 nodes in the k3s cluster (1 server + N-1 agents)."
  type        = number
  default     = 2
}

variable "allowed_ssh_cidr" {
  description = "CIDR allowed to reach port 22: set this to YOUR current public IP /32, never 0.0.0.0/0."
  type        = string
}

variable "key_pair_name" {
  description = "Name of an EC2 key pair already created in this AWS account, used for SSH access."
  type        = string
}

variable "github_org_repo" {
  description = "GitHub \"org/repo\" string allowed to assume the CI OIDC role, e.g. \"jesse/hermes-dispatch\"."
  type        = string
}
