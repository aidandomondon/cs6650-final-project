# Relay infrastructure
#
#   clients -- ws -> ALB :80 -> ECS Fargate task :8080 (relay) -> DynamoDB
#                                      |__ stdout -> CloudWatch Logs

#   - The default VPC and its public subnets are used, so no NAT gateway is
#     needed

terraform {
  required_version = ">= 1.5"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

provider "aws" {
  region = var.region
  default_tags {
    tags = { Project = var.project }
  }
}

data "aws_caller_identity" "current" {}

data "aws_iam_role" "lab" {
  name = "LabRole"
}

data "aws_vpc" "default" {
  default = true
}

data "aws_subnets" "default" {
  filter {
    name   = "vpc-id"
    values = [data.aws_vpc.default.id]
  }
  filter {
    name   = "availability-zone"
    values = ["${var.region}a", "${var.region}b", "${var.region}c", "${var.region}d"]
  }
}
