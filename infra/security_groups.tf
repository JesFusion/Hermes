# This is the only network boundary for publicly-addressed nodes; every rule here exists
# because something specific needs it, not as a default-open convenience.
resource "aws_security_group" "k3s_node" {
  name        = "${var.project_name}-k3s-node"
  description = "Hermes k3s node traffic: SSH (restricted), HTTP/HTTPS, and inter-node k3s ports only"
  vpc_id      = aws_vpc.main.id

  ingress {
    description = "SSH, restricted to the operator's own IP"
    from_port   = 22
    to_port     = 22
    protocol    = "tcp"
    cidr_blocks = [var.allowed_ssh_cidr]
  }

  ingress {
    description = "HTTP, Traefik ingress"
    from_port   = 80
    to_port     = 80
    protocol    = "tcp"
    cidr_blocks = ["0.0.0.0/0"]
  }

  ingress {
    description = "HTTPS, Traefik ingress"
    from_port   = 443
    to_port     = 443
    protocol    = "tcp"
    cidr_blocks = ["0.0.0.0/0"]
  }

  ingress {
    description = "k3s API server, node-to-node only"
    from_port   = 6443
    to_port     = 6443
    protocol    = "tcp"
    self        = true
  }

  ingress {
    description = "Flannel VXLAN overlay network, node-to-node only"
    from_port   = 8472
    to_port     = 8472
    protocol    = "udp"
    self        = true
  }

  ingress {
    description = "kubelet metrics/exec, node-to-node only"
    from_port   = 10250
    to_port     = 10250
    protocol    = "tcp"
    self        = true
  }

  egress {
    description = "Unrestricted outbound, needed to pull images from ECR/Docker Hub and apt packages"
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }

  tags = { Name = "${var.project_name}-k3s-node-sg" }
}
