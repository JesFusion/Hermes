data "aws_ami" "ubuntu" {
  most_recent = true
  owners      = ["099720109477"] # Canonical's official AWS account; pinning this prevents a spoofed public AMI with a matching name filter

  filter {
    name   = "name"
    values = ["ubuntu/images/hvm-ssd/ubuntu-jammy-22.04-amd64-server-*"]
  }
  filter {
    name   = "virtualization-type"
    values = ["hvm"]
  }
}

resource "random_password" "k3s_token" {
  length  = 48
  special = false
}

resource "aws_instance" "server" {
  ami                         = data.aws_ami.ubuntu.id
  instance_type               = var.instance_type
  subnet_id                   = aws_subnet.public[0].id
  vpc_security_group_ids      = [aws_security_group.k3s_node.id]
  iam_instance_profile        = aws_iam_instance_profile.node.name
  key_name                    = var.key_pair_name
  associate_public_ip_address = true

  root_block_device {
    volume_type = "gp3"
    volume_size = 8
  }

  user_data = <<-EOT
    set -euo pipefail
    export K3S_TOKEN="${random_password.k3s_token.result}"
    curl -sfL https://get.k3s.io | INSTALL_K3S_EXEC="server --write-kubeconfig-mode 644 --tls-san $(curl -s http://169.254.169.254/latest/meta-data/public-ipv4)" sh -
    apt-get update -y
    apt-get install -y git
    curl -sfL https://raw.githubusercontent.com/kubernetes-sigs/kustomize/master/hack/install_kustomize.sh | bash
    mv kustomize /usr/local/bin/kustomize
  EOT

  tags = { Name = "${var.project_name}-k3s-server" }
}

resource "aws_instance" "agent" {
  count                       = var.node_count - 1
  ami                         = data.aws_ami.ubuntu.id
  instance_type               = var.instance_type
  subnet_id                   = aws_subnet.public[count.index + 1].id
  vpc_security_group_ids      = [aws_security_group.k3s_node.id]
  iam_instance_profile        = aws_iam_instance_profile.node.name
  key_name                    = var.key_pair_name
  associate_public_ip_address = true
  depends_on                  = [aws_instance.server] # agent's user_data dials the server's private IP; it must be running, not just mid-boot, for the join to succeed

  root_block_device {
    volume_type = "gp3"
    volume_size = 8
  }

  user_data = <<-EOT
    set -euo pipefail
    export K3S_TOKEN="${random_password.k3s_token.result}"
    export K3S_URL="https://${aws_instance.server.private_ip}:6443"
    curl -sfL https://get.k3s.io | sh -
  EOT

  tags = { Name = "${var.project_name}-k3s-agent-${count.index}" }
}
