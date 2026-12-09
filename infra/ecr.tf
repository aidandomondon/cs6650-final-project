
resource "aws_ecr_repository" "relay" {
  name         = "${var.project}-relay"
  force_delete = true
}

locals {
  sync_dir = abspath("${path.module}/../sync") # docker build context

  # Hash of all relay sources: the image tag changes whenever the code does, which
  # makes Terraform register a new task definition and redeploy.
  src_files = sort(concat(
    tolist(fileset(local.sync_dir, "**/*.go")),
    ["go.mod", "go.sum", "Dockerfile"],
  ))
  src_hash  = sha1(join("", [for f in local.src_files : filesha1("${local.sync_dir}/${f}")]))
  image_tag = substr(local.src_hash, 0, 12)
  image     = "${aws_ecr_repository.relay.repository_url}:${local.image_tag}"
}


resource "terraform_data" "relay_image" {
  triggers_replace = [local.image]

  provisioner "local-exec" {
    working_dir = local.sync_dir
    command     = <<-EOT
      set -e
      aws ecr get-login-password --region ${var.region} \
        | docker login --username AWS --password-stdin ${split("/", aws_ecr_repository.relay.repository_url)[0]}
      docker build --platform linux/amd64 -t ${local.image} .
      docker push ${local.image}
    EOT
  }
}
